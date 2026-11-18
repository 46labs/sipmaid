package endpoint

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// inviteAckKey scopes the inviteAckRouting map by Call-ID + CSeq number
// + the 2xx's To-tag (localTag). The To-tag distinguishes forked
// branches: each branch's 2xx carries a distinct To-tag, and the ACK
// echoes it, so the ACK routes to the answered branch's State. For a
// non-forked call localTag is sipgo's per-call uuid To-tag — published
// and looked up identically, so behavior is unchanged.
type inviteAckKey struct {
	callID   string
	cseq     uint32
	localTag string
}

// reliableProvisionalAllowed reports whether sipmaid should attach
// RSeq + Require:100rel to an outbound 1xx response. Three gates
// (RFC 3262):
//  1. Local participant has opted in via Reliable100rel=true.
//  2. Peer's INVITE advertised support — either Supported:100rel or
//     Require:100rel header.
//  3. (Caller verifies StatusCode > 100 so 100 Trying is excluded.)
//
// Returns false on any gate failure; sender omits the RSeq/Require
// headers and the response is non-reliable. allowIllegal (the step's
// @allow_illegal) skips gate 2 so a scenario can send an unsolicited
// reliable provisional (RFC 3262 §3 SHOULD NOT).
func reliableProvisionalAllowed(cfg types.Participant, req *sip.Request, allowIllegal bool) bool {
	if !cfg.Reliable100rel {
		return false
	}
	if req == nil {
		return false
	}
	if allowIllegal {
		return true
	}
	return optionTagPresent(req, "Supported", "100rel") ||
		optionTagPresent(req, "Require", "100rel")
}

// optionTagPresent scans the named header for an option tag (case-
// insensitive token match). RFC 3261 §7.3.1 permits multiple instances
// of a header name in one message, with option tags split across
// instances (e.g., Supported: replaces ⏎ Supported: 100rel), so every
// instance is scanned (GetHeaders), not only the first.
func optionTagPresent(msg sip.Message, headerName, tag string) bool {
	for _, h := range msg.GetHeaders(headerName) {
		for raw := range strings.SplitSeq(h.Value(), ",") {
			if strings.EqualFold(strings.TrimSpace(raw), tag) {
				return true
			}
		}
	}
	return false
}

// initialRSeq returns a fresh random 31-bit positive RSeq value per
// RFC 3262 §7.1 (1 ≤ value ≤ 2^31 - 1). Uses crypto/rand so seeding
// is independent of math/rand's global state in test runs.
func initialRSeq() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Fallback to a fixed-but-nonzero value if crypto rand
		// somehow fails; an RSeq of 1 still increments cleanly.
		return 1
	}
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v &= 0x7FFFFFFF
	if v == 0 {
		v = 1
	}
	return v
}

// sendResponse builds and sends a SIP response to the last received request
// for the relevant method. It waits for a pending server transaction to
// become available (e.g. from an incoming INVITE) before sending.
func (d *Diago) sendResponse(ctx context.Context, c *call, step types.Step) error {
	if done, err := d.cancelAnsweredByTxLayer(ctx, c, step); done {
		return err
	}

	pt, _, err := d.waitForPendingTx(ctx, c, step)
	if err != nil {
		return err
	}
	return d.respondTo(ctx, c, pt, step)
}

// respondTx sends res to req on tx. On a reliable transport a final response
// to a non-INVITE request moves sipgo's transaction to Completed with Timer J
// at zero (RFC 3261 §17.2.2), fired from its own goroutine; when that
// goroutine runs first, Respond returns ErrTransactionTerminated for a
// response it sent. A transport failure wraps ErrTransactionTransport.
func respondTx(tx sip.ServerTransaction, req *sip.Request, res *sip.Response) error {
	live := tx.Err() == nil
	err := tx.Respond(res)
	if live && errors.Is(err, sip.ErrTransactionTerminated) && sip.IsReliable(req.Transport()) && !req.IsInvite() && !res.IsProvisional() {
		return nil
	}
	return err
}

// respondTo sends step's response on pt, a transaction already claimed: by
// waitForPendingTx for a step, or by the handler for a refresh it answers.
func (d *Diago) respondTo(ctx context.Context, c *call, pt pendingTransaction, step types.Step) error {
	op := &respondOp{d: d, c: c, pt: pt, step: step}
	op.branchTag()
	if err := op.responseSDP(); err != nil {
		return err
	}
	if err := op.buildResponse(); err != nil {
		return err
	}
	op.transitionOffer()
	op.recordSent()
	op.publishAckRouting()
	op.beforeRespond()

	if err := d.awaitObservedFinals(ctx); err != nil {
		return err
	}
	err := respondTx(pt.tx, pt.req, op.res)
	if err != nil && op.offerIn2xx {
		op.respDialog.TakeOfferIn2xx(cseqNo(pt.req))
	}
	// sipgo's Respond returns tx.Err() at the end, which retains
	// ErrTransactionCanceled after a CANCEL was received earlier. The
	// underlying actRespondComplete still puts the response on the wire
	// (passResp inside the FSM). Swallow the error ONLY in the canonical
	// case: a 487 Request Terminated on an INVITE that was just CANCELed.
	// Narrowing avoids hiding genuine post-CANCEL response failures with
	// other status codes; per RFC 3261 §9.2 the only response a UAS sends
	// to a CANCELed pending INVITE is 487.
	if err != nil &&
		errors.Is(err, sip.ErrTransactionCanceled) &&
		string(pt.req.Method) == "INVITE" &&
		step.StatusCode == 487 {
		err = nil
	}
	if err == nil && op.preview && len(op.attachedSDP) > 0 {
		d.initRTP(c) // early media flows from the preview on the wire
	}
	if err == nil && len(op.sdpBody) > 0 && sameAudio(op.sdpBody, op.attachedSDP) {
		d.noteWish(c, op.respDialog, step, false)
	}
	op.settleExchange(err)
	op.fireOnResponseSent(err)
	op.release()
	return err
}

// respondOp is one response on its way out: what respondTo's steps share,
// from the branch resolution to the transaction's Respond.
type respondOp struct {
	d    *Diago
	c    *call
	pt   pendingTransaction
	step types.Step

	// respDialog is the dialog the response is scoped to: pt.dialog, or for
	// a branched step the per-branch State, so a forked response does not
	// corrupt the parent's OfferState.
	respDialog *dialog.State
	sentToTag  string
	// reliable is an effectively reliable 1xx (RFC 3262 §3): @reliable on a
	// response to an INVITE whose sender advertised 100rel. 100 Trying is
	// hop-by-hop and never reliable.
	reliable bool

	role                              SDPRole
	sdpBody                           []byte
	answeredFromFork, offeredFromFork bool
	// offerDialog keys a 2xx offer's exchange: the answering branch on a new
	// dialog, else the transaction's dialog.
	offerDialog *dialog.State
	preview     bool

	res          *sip.Response
	attachedSDP  []byte // the SDP actually on the wire
	ackKey       inviteAckKey
	ackPublished bool
	offerIn2xx   bool
}

// branchTag resolves the dialog the response is scoped to and the To-tag it
// carries, which stays the same across every response to the transaction
// (RFC 3261 §8.2.6.2).
func (op *respondOp) branchTag() {
	op.respDialog = op.pt.dialog
	if op.step.Branch != "" {
		parent := forkParentName(op.pt.dialog)
		bs, tag := op.c.dialogs.ResolveOrCreateBranch(parent, op.step.Branch, func() string {
			return sip.GenerateTagN(16)
		})
		if bs != nil {
			op.respDialog = bs
		}
		op.sentToTag = tag
		if op.respDialog != nil {
			op.respDialog.SetLocalTag(tag)
		}
	} else if op.pt.dialog != nil {
		op.sentToTag = op.pt.dialog.EnsureLocalTag(func() string {
			return sip.GenerateTagN(16)
		})
	}
	// Reliable provisional responses are an INVITE-only feature (RFC 3262
	// §3); a PRACK or UPDATE paired with a scripted @reliable 1xx is not one.
	op.reliable = op.step.Reliable && op.step.StatusCode > 100 && op.step.StatusCode < 200 &&
		op.pt.req != nil && op.pt.req.Method == sip.INVITE &&
		reliableProvisionalAllowed(op.d.cfg, op.pt.req, op.step.AllowIllegal)
}

// responseSDP decides the response's body: the role its SDP plays
// (SDPRoleFor) and the description for it, from the running session, a
// fork, or an early-media preview. The role drives the OfferState
// transition; Invalid is logged and the body suppressed. An overlapping
// re-INVITE's response carries no generated SDP and moves no O/A state:
// the owner's exchange holds both.
func (op *respondOp) responseSDP() error {
	d, c, pt, step := op.d, op.c, op.pt, op.step
	if c.mediaSession() != nil && op.respDialog != nil && !pt.overlap {
		op.role = SDPRoleFor(DirectionOutbound, string(pt.req.Method), step.StatusCode, op.respDialog.OfferState(), op.respDialog.InviteOACompleted())
		// Only an effectively reliable 1xx carries SDP (RFC 3262 §3). Any
		// other 1xx stays bodyless even when the role table classifies the
		// body as Answer/Offer, or sipmaid would put SDP on every 18x and
		// latch inviteOACompleted, corrupting the canonical "180 (no SDP) →
		// 200 (answer)" early-offer flow.
		is1xx := step.StatusCode >= 100 && step.StatusCode < 200
		if is1xx && !op.reliable {
			op.role = SDPRoleNone
			// An early-media preview renders the description to come, the
			// answer or (to a bodyless INVITE) the 2xx's offer, and keeps no
			// offer/answer state (RFC 6337 §3.1.1). Only an answer's starts
			// media: an offer's still waits for the ACK.
			if step.SDP != nil && step.SDP.Preview {
				role := SDPRoleAnswer
				if len(sdpFromMessage(pt.req.ContentType(), pt.req.Body())) == 0 {
					role = SDPRoleOffer
				}
				op.preview = role == SDPRoleAnswer
				var derr error
				if op.sdpBody, _, derr = d.buildLocalSDPFor(c, step, role, op.respDialog, nil, 0, dialog.RoleNone); derr != nil {
					return derr
				}
			}
		}
		// An answer from codecs the offer did not carry is no answer
		// (RFC 3264 §6.1); the scenario scripted a response a peer would
		// not send.
		if (op.role == SDPRoleAnswer || op.preview) && pt.unanswerable != "" && !step.SDP.SuppressSDP() && !step.AllowIllegal {
			return fmt.Errorf("diago %q: a %d cannot answer the INVITE: %s; a peer answers 488 Not Acceptable Here",
				d.name, step.StatusCode, pt.unanswerable)
		}
		switch op.role {
		case SDPRoleOffer, SDPRoleAnswer:
			// `@sdp.mode delayed` suppresses generation here too, so a
			// bodyless 2xx is authorable. The role is left intact: only
			// the body is withheld, and the transition below keys on the
			// SDP actually attached.
			if step.SDP.SuppressSDP() {
				break
			}
			var derr error
			var xcseq uint32
			if pt.req.Method == sip.INVITE && step.StatusCode >= 200 && step.StatusCode < 300 {
				xcseq = cseqNo(pt.req)
			}
			// A new dialog's INVITE on a call with RTP armed (a delayed-offer
			// transfer INVITE) moves the call's one stream, as a re-INVITE does.
			// Its exchange is the answering branch's, which the ACK reaches.
			newDialog := !hasToTag(pt.req) && c.media.load().rtp != nil
			op.offerDialog = pt.dialog
			if newDialog {
				op.offerDialog = op.respDialog
			}
			if xcseq != 0 && op.role == SDPRoleOffer && !pt.overlap && (newDialog || op.respDialog.CurrentPhase() == dialog.PhaseUpdating) {
				// The 2xx to a bodyless re-INVITE, or a new dialog's, offers
				// from a fork; the ACK's answer settles it.
				op.sdpBody, op.offeredFromFork, derr = d.buildForkOffer(c, step, op.offerDialog, xcseq, dialog.RoleUAS, newDialog)
			} else {
				op.sdpBody, op.answeredFromFork, derr = d.buildLocalSDPFor(c, step, op.role, op.respDialog, pt.dialog, xcseq, dialog.RoleUAS)
			}
			if derr != nil {
				return derr
			}
		case SDPRoleInvalid:
			log.Printf("diago %q: outbound %d %s in OfferState=%s — RFC 3264 violation (warn-only, body suppressed)",
				d.name, step.StatusCode, pt.req.Method, op.respDialog.OfferState())
		}
	} else if op.respDialog != nil && c.mediaSession() == nil && pt.req != nil &&
		pt.req.Method == sip.INVITE && step.StatusCode >= 200 && step.StatusCode < 300 &&
		len(sdpFromMessage(pt.req.ContentType(), pt.req.Body())) == 0 {
		// A 2xx answering a bodyless INVITE on a call with no media
		// session cannot carry the delayed offer, so the exchange dies
		// here rather than at the ACK. serverCreateCall infers media
		// intent from inbound SDP presence (session.go), which a
		// delayed-offer INVITE cannot signal: bodyless is exactly what
		// the benchmark's signaling-only bulk calls look like. Loud
		// rather than silent — the shape is indistinguishable on the
		// wire, so only explicit server-side intent can fix it.
		log.Printf("diago %q: %d to a bodyless INVITE on a media-less call — no delayed offer generated (server-created calls infer media intent from inbound SDP)",
			d.name, step.StatusCode)
	}
	return nil
}

// buildResponse renders the response: status and reason, the SDP (a
// multipart step routes it into its generated part in applyStepPayload, so
// the response starts bodyless), the To-tag, Contact on a 2xx (RFC 3261
// §13.3.1.4), RSeq and Require on a reliable 1xx with Contact on a 18x for
// the PRACK's routing (RFC 3262, RFC 3261 §13.2), Allow and Supported on an
// INVITE 2xx, and the step's headers and body.
func (op *respondOp) buildResponse() error {
	d, pt, step := op.d, op.pt, op.step
	// The step's label names the phrase; a step built in code carries it in
	// Method.
	reason := types.StatusReason(step.Label)
	if reason == "" {
		reason = step.Method
	}
	if reason == "" {
		reason = reasonPhrase(step.StatusCode)
	}
	if len(op.sdpBody) > 0 && generatedSent(step) {
		op.sdpBody = op.c.stampSent(op.respDialog, false, op.sdpBody)
	}
	initialBody := op.sdpBody
	if len(bodyParts(step)) > 0 {
		initialBody = nil
	}
	res := sip.NewResponseFromRequest(pt.req, step.StatusCode, reason, initialBody)
	if len(initialBody) > 0 && op.respDialog != nil {
		res.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	}
	// NewResponseFromRequest adds a fresh uuid tag per call; the resolved
	// tag replaces it. An in-dialog request already carries our tag, and
	// the response echoes it.
	if op.sentToTag != "" && !hasToTag(pt.req) {
		if to := res.To(); to != nil {
			to.Params.Add("tag", op.sentToTag)
		}
	}
	if step.StatusCode >= 200 && step.StatusCode < 300 {
		res.AppendHeader(d.contact())
	}
	if op.reliable && pt.dialog != nil {
		rseq := pt.dialog.NextOutboundRSeq(initialRSeq)
		// The request's CSeq and method, so an inbound PRACK can be
		// validated against the full RAck triplet.
		pt.dialog.RecordSentReliableProvisional(rseq, cseqNo(pt.req), string(pt.req.Method))
		res.AppendHeader(sip.NewHeader("RSeq", strconv.FormatUint(uint64(rseq), 10)))
		res.AppendHeader(sip.NewHeader("Require", "100rel"))
		if step.StatusCode >= 180 {
			res.AppendHeader(d.contact())
		}
	}
	// An OPTIONS answered without a step advertises them too (RFC 3261 §11.2).
	if (pt.req.Method == sip.INVITE || pt.req.Method == sip.OPTIONS && step.Auto) && step.StatusCode >= 200 && step.StatusCode < 300 {
		d.capabilityHeaders(res)
	}
	if err := applyStepPayload(step, op.sdpBody, res); err != nil {
		return fmt.Errorf("diago %q: apply payload: %w", d.name, err)
	}
	op.res = res
	// OfferState keys on the SDP actually on the wire, not on which step
	// annotation produced it: a multipart response can carry its SDP from
	// a file= part, and one carrying no SDP part at all must not record an
	// answer.
	op.attachedSDP = sdpFromMessage(res.ContentType(), res.Body())
	return nil
}

// transitionOffer moves the dialog's offer/answer state for the SDP on the
// wire. The role still gates the transition, so a non-SDP-role response
// with an SDP part stays inert; such a body after the early O/A cycle
// closed is the negative-test path, logged as a violation (RFC 3261
// §13.2.1, RFC 3262 §5).
func (op *respondOp) transitionOffer() {
	d, pt, step := op.d, op.pt, op.step
	// A rejected request's offer is void (RFC 3264 §5.6, RFC 3261 §14.1).
	if step.StatusCode >= 300 && pt.dialog != nil && !pt.overlap {
		pt.dialog.RollbackOfferIfPending(cseqNo(pt.req), string(pt.req.Method))
	}
	if op.respDialog != nil && len(op.attachedSDP) > 0 &&
		(op.role == SDPRoleOffer || op.role == SDPRoleAnswer) {
		// A transactional snapshot on the branch-scoped dialog: a 2xx or
		// reliable 1xx pairs the request CSeq so a later 4xx can roll back.
		op.respDialog.SnapshotOfferForTransaction(cseqNo(pt.req), string(pt.req.Method))
		op.respDialog.SetOfferState(nextOfferStateAfter(op.respDialog.OfferState(), op.role, DirectionOutbound))
		// An outbound answer closes the INVITE transaction's cycle.
		if op.role == SDPRoleAnswer {
			op.respDialog.SetInviteOACompleted(true)
		}
	}
	// Only a role-None body is inspected: a canonical answer has just
	// transitioned to OfferNone with inviteOACompleted latched, and
	// bodyForbidden would read that post-transition state as a violation.
	if op.respDialog != nil && op.role == SDPRoleNone && len(op.attachedSDP) > 0 &&
		bodyForbidden(string(pt.req.Method), step.StatusCode, op.respDialog.OfferState(), op.respDialog.InviteOACompleted()) {
		op.respDialog.LogEvent(dialog.EventSdpRoleViolation)
		log.Printf("diago %q: outbound %d %s carries SDP body after early O/A closed — RFC 3261 §13.2.1 violation",
			d.name, step.StatusCode, pt.req.Method)
	}
}

// recordSent keeps the response for assertions, the log and the capture;
// an answer no step sent is not what a step's assertions read.
func (op *respondOp) recordSent() {
	if op.step.Auto {
		latchSentSDP(op.c, op.res)
	} else {
		op.d.captureLastSent(op.c, nil, op.res)
	}
	entry := outboundLog(op.res)
	entry.Auto = op.step.Auto
	entry.Probe = op.step.Auto && op.pt.req.Method == sip.OPTIONS
	op.c.mu.Lock()
	op.c.logMessage(entry)
	op.c.mu.Unlock()
	op.d.captureSIPMessage(captureDirectionOutbound, op.res)
}

// publishAckRouting prepares an INVITE 2xx before Respond, so that on
// loopback, where the ACK can arrive before Respond returns, the OnAck
// handler finds both the routing entry and the FSM in PhaseAnswering.
// Without this ordering the early ACK would see PhaseRinging, the
// EventAckReceived gate would drop the transition, and the dialog would
// stick in Answering. A re-INVITE 2xx (PhaseUpdating) publishes only the
// routing, so an answer in its ACK reaches the dialog and the exchange;
// its FSM completion is SDP-driven, after Respond.
func (op *respondOp) publishAckRouting() {
	c, pt, step := op.c, op.pt, op.step
	if op.respDialog == nil || pt.overlap || string(pt.req.Method) != "INVITE" ||
		step.StatusCode < 200 || step.StatusCode >= 300 {
		return
	}
	reinvite := op.respDialog.CurrentPhase() == dialog.PhaseUpdating
	// The key includes the To-tag actually sent on this 2xx: the
	// branch tag when forking, or sipgo's per-call uuid otherwise. The peer
	// echoes this exact tag in the ACK's To header.
	op.ackKey = inviteAckKey{callID: msgCallID(pt.req), cseq: cseqNo(pt.req), localTag: tagOf(op.res.To())}
	c.mu.Lock()
	c.inviteAckRouting[op.ackKey] = op.respDialog
	if step.Auto {
		if c.autoAcks == nil {
			c.autoAcks = map[inviteAckKey]bool{}
		}
		c.autoAcks[op.ackKey] = true
	}
	c.mu.Unlock()
	op.ackPublished = true
	if reinvite {
		return
	}
	// Promote the answered branch: rebind the parent name to this branch
	// State so subsequent in-dialog requests build from it. The
	// transaction's originating dialog (pt.dialog) names the parent, not
	// c.dialogs.ActiveName(). No-op for non-forked / branch-zero.
	if step.Branch != "" {
		c.dialogs.Promote(forkParentName(pt.dialog), op.respDialog.BranchTag)
	}
	// EventAnswerSent is "we are about to send the 2xx", before the wire
	// call regardless of how fast the peer's ACK loops back.
	transitionOn(op.respDialog, dialog.EventAnswerSent)
	// UAS mirror of the UAC's captureDialogState on 2xx receipt: the dialog
	// is established, so in-dialog requests build via the in-dialog path
	// (Call-ID, RemoteTag, RemoteURI and RouteSet were captured at INVITE
	// receipt; the LocalTag was minted in branchTag).
	op.respDialog.SetEstablished(true)
}

// beforeRespond notes what the response commits the dialog to once it is
// on the wire: a 2xx offer from a fork that the step's edits replaced is
// dropped, a 2xx offer awaits its answer in the ACK, a 2xx to REFER opens
// the subscription (RFC 3515; its state is NOTIFY-driven), and the first
// 1xx is marked for RFC 3311 §5.1 UPDATE gating.
func (op *respondOp) beforeRespond() {
	d, c, pt, step := op.d, op.c, op.pt, op.step
	// The fork's offer must be what goes out before the ACK can answer
	// it, which on loopback may be before Respond returns.
	if op.offeredFromFork && !sameAudio(op.sdpBody, op.attachedSDP) {
		d.dropExchange(c, op.offerDialog, cseqNo(pt.req), dialog.RoleUAS)
		op.offeredFromFork = false
	}
	op.offerIn2xx = op.respDialog != nil && !pt.overlap && pt.req.Method == sip.INVITE &&
		step.StatusCode >= 200 && step.StatusCode < 300 && op.role == SDPRoleOffer &&
		len(op.attachedSDP) > 0
	if op.offerIn2xx {
		op.respDialog.SetOfferIn2xx(cseqNo(pt.req))
	}
	if string(pt.req.Method) == "REFER" && step.StatusCode >= 200 && step.StatusCode < 300 && pt.dialog != nil {
		pt.dialog.CreateSubscription("refer", cseqNo(pt.req))
	}
	if pt.dialog != nil && step.StatusCode >= 100 && step.StatusCode < 200 && !pt.dialog.HasFirstProvisional() {
		pt.dialog.SetFirstProvisional(true)
	}
}

// settleExchange commits the received re-INVITE's exchange once its 2xx
// answer, built from the fork, is on the wire; any other final drops it.
// An explicit body that replaced the fork's answer is not it; a 2xx offer
// from the fork waits for the ACK's answer (OnAck).
func (op *respondOp) settleExchange(err error) {
	d, c, pt, step := op.d, op.c, op.pt, op.step
	if pt.req.Method != sip.INVITE || step.StatusCode < 200 || pt.overlap {
		return
	}
	switch {
	case err == nil && step.StatusCode < 300 && op.answeredFromFork && len(op.attachedSDP) > 0 && sameAudio(op.sdpBody, op.attachedSDP):
		d.commitAnswerSent(c, pt.dialog, cseqNo(pt.req), dialog.RoleUAS)
	case err == nil && step.StatusCode < 300 && op.offeredFromFork:
	case op.offeredFromFork:
		d.dropExchange(c, op.offerDialog, cseqNo(pt.req), dialog.RoleUAS)
	default:
		d.dropExchange(c, pt.dialog, cseqNo(pt.req), dialog.RoleUAS)
	}
}

// fireOnResponseSent fires the UAS-side FSM events on the dialog the
// request was received on, once the wire transmission was genuine (err
// nil after the 487 swallow). Events are phase-gated:
//   - INVITE 2xx from PhaseRinging: the routing and EventAnswerSent went
//     out before Respond (publishAckRouting); nothing more here.
//   - INVITE 2xx from PhaseUpdating, owned by this side: re-INVITE accept,
//     SDP-driven EventHeld or EventResumed.
//   - INVITE 4xx-6xx from PhaseUpdating, owned by this side: re-INVITE
//     reject, EventReInviteRejected restoring the pre-update phase. The
//     ownership gate tells "rejecting the inbound that put me in Updating"
//     from "491 to a crossing inbound while my own re-INVITE is in flight"
//     (RFC 3261 §14.2 glare).
//   - INVITE 487 outside PhaseUpdating: EventCancelConfirmed.
//   - INVITE 401/407 to an initial INVITE: EventChallenged; the peer's
//     credentialed retry is a fresh initial INVITE.
//   - INVITE 4xx-6xx otherwise: EventErrorResponse, except a 491 in the
//     glare case, which produces no event while the own re-INVITE resolves.
//   - BYE 2xx: EventByeOKSent.
//
// A failed Respond rolls the ACK routing back so a stale entry cannot
// misroute an ACK from a later transaction reusing the CSeq. The FSM
// transition stays: Answering with no ACK times out on the scenario
// deadline and surfaces the wire failure, and the FSM has no Answering →
// Ringing edge to reverse it with. An overlapping re-INVITE's final is
// state-neutral whatever order it and the owner's final go out in.
func (op *respondOp) fireOnResponseSent(err error) {
	d, c, pt, step := op.d, op.c, op.pt, op.step
	if err != nil {
		if op.ackPublished {
			c.mu.Lock()
			delete(c.inviteAckRouting, op.ackKey)
			delete(c.autoAcks, op.ackKey)
			c.mu.Unlock()
		}
		return
	}
	if op.respDialog == nil || pt.overlap {
		return
	}
	method := string(pt.req.Method)
	phase := op.respDialog.CurrentPhase()
	updateDir := op.respDialog.UpdatingDirection()
	ownsUpdate := op.respDialog.OwnsUpdate(dialog.RoleUAS, cseqNo(pt.req))
	switch {
	case method == "INVITE" && step.StatusCode == 487 && phase != dialog.PhaseUpdating:
		transitionOn(op.respDialog, dialog.EventCancelConfirmed)
	case method == "INVITE" && step.StatusCode >= 200 && step.StatusCode < 300 && ownsUpdate:
		// The answer this side sent wins (RFC 3264), as on the UAC; a 2xx
		// with no SDP falls back to the re-INVITE's offer.
		d.endReInvite(c, pt.dialog, false)
		negotiated := op.attachedSDP
		if len(negotiated) == 0 {
			negotiated = sdpFromMessage(pt.req.ContentType(), pt.req.Body())
		}
		if directionIsHeld(negotiated) {
			transitionOn(op.respDialog, dialog.EventHeld)
		} else {
			transitionOn(op.respDialog, dialog.EventResumed)
		}
	case method == "INVITE" && step.StatusCode >= 200 && step.StatusCode < 300:
		// Initial INVITE acceptance: published before Respond.
	case method == "INVITE" && step.StatusCode >= 300 && ownsUpdate:
		// A failed re-INVITE leaves the session as it was (RFC 3261 §14.1).
		d.endReInvite(c, pt.dialog, true)
		transitionOn(op.respDialog, dialog.EventReInviteRejected)
	case method == "INVITE" && (step.StatusCode == 401 || step.StatusCode == 407) && phase != dialog.PhaseUpdating:
		transitionOn(op.respDialog, dialog.EventChallenged)
		op.respDialog.ResetChallenged()
	case method == "INVITE" && step.StatusCode >= 300:
		if phase != dialog.PhaseUpdating || updateDir != dialog.RoleUAC {
			transitionOn(op.respDialog, dialog.EventErrorResponse)
		}
	case method == "BYE" && step.StatusCode >= 200 && step.StatusCode < 300:
		transitionOn(op.respDialog, dialog.EventByeOKSent)
	}
}

// release lets the handler goroutine return on a final response:
//   - 2xx INVITE: now. The tx transitions to Accepted and the ACK arrives
//     on a separate in-dialog transaction, so the INVITE server tx can go.
//   - 3xx-6xx INVITE (487 included): not yet. The ACK to a non-2xx is part
//     of the same INVITE transaction (Completed → Confirmed on the ACK); a
//     premature TerminateGracefully would close tx.done before the ACK
//     lands and log "ACK missed". The Acks drainer on this tx closes done
//     after the ACK.
//   - Non-INVITE: on any final.
func (op *respondOp) release() {
	if op.pt.done == nil {
		return
	}
	switch {
	case op.step.StatusCode >= 200 && op.step.StatusCode < 300:
		close(op.pt.done)
	case op.step.StatusCode >= 300 && string(op.pt.req.Method) != "INVITE":
		close(op.pt.done)
	}
}

// cancelAnsweredByTxLayer passes a scripted 200 to a CANCEL that sipgo's
// transaction layer already answered (it never reaches a handler), once
// OnCancel has seen an unmatched CANCEL on the step's dialog.
func (d *Diago) cancelAnsweredByTxLayer(ctx context.Context, c *call, step types.Step) (bool, error) {
	if step.StatusCode != 200 || (step.Method != "CANCEL" && step.ExpectedCSeqMethod != "CANCEL") {
		return false, nil
	}
	// A step without @dialog runs on the active dialog, as in
	// waitForPendingTx.
	scope := step.Dialog
	if scope == "" {
		scope = c.dialogs.ActiveName()
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		c.mu.Lock()
		// An unmatched CANCEL on this dialog has its own transaction.
		for _, pt := range c.pendingTx["CANCEL"] {
			if forkParentName(pt.dialog) == scope {
				c.mu.Unlock()
				return false, nil
			}
		}
		if c.takeCancel(scope) {
			c.logMessage(LoggedMessage{Direction: "outbound", Status: 200})
			// sipgo's 200 never passes here: clear the last-sent state so a
			// sender-side assertion fails instead of reading an old message.
			c.lastSentHeaders = map[string]string{}
			c.lastSentBody = nil
			c.lastSentReason = ""
			c.lastSentResp = ResponseCopy{}
			c.mu.Unlock()
			return true, nil
		}
		c.mu.Unlock()

		select {
		case <-c.pendingTxNotify:
		case <-deadline.C:
			return true, fmt.Errorf("diago %q: 200 to CANCEL with no CANCEL received", d.name)
		case <-ctx.Done():
			return true, ctx.Err()
		}
	}
}

// waitForPendingTx polls for a pending server transaction matching the step.
// It returns immediately if one is already available, otherwise it waits
// up to 5 seconds (or until the context is cancelled) for a request to arrive
// that creates the pending transaction.
//
// A Mermaid response step has no Method (a "200 OK" label is status only),
// and without a hint the fallback prefers INVITE, routing a 200 to PRACK to
// a pending INVITE. The runner's CSeq pairing (Step.ExpectedCSeqMethod) is
// the first preference.
func (d *Diago) waitForPendingTx(ctx context.Context, c *call, step types.Step) (pendingTransaction, string, error) {
	// Preference order:
	//   1. step.Method (explicit Go integration test override)
	//   2. step.ExpectedCSeqMethod (runner-stamped CSeq pairing — covers
	//      .md scenarios where parser leaves step.Method empty)
	//   3. Method fallback list (legacy single-tx flows that pre-date
	//      CSeq pairing). PRACK/UPDATE/REFER/NOTIFY/INFO/MESSAGE come
	//      AFTER INVITE so legacy scenarios with one pending INVITE
	//      still match — but step 2 above ensures multi-tx scenarios
	//      route correctly.
	candidates := []string{step.Method, step.ExpectedCSeqMethod, "INVITE", "BYE", "CANCEL", "OPTIONS", "REGISTER", "PRACK", "UPDATE", "REFER", "NOTIFY", "INFO", "MESSAGE"}

	// Event-driven: block on c.pendingTxNotify (signaled when a server
	// transaction is inserted) rather than polling a 10ms ticker per call —
	// at high concurrent-setup load a per-call ticker is needless timer-heap
	// churn. The transaction is usually already present on the first check.
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()

	// A runner-paired step waits for every request of its method sent so
	// far, then answers the paired one: arrival order is not send order.
	// Direct Send calls carry no ordinal and keep the method fallback.
	pairedMethod := strings.ToUpper(step.ExpectedCSeqMethod)
	// A CANCEL that matched an INVITE never gets a transaction here.
	paired := pairedMethod != "" && pairedMethod != "CANCEL" && step.ExpectedRequestOrdinal > 0
	wantSeen := max(step.ExpectedRequestOrdinal, step.ExpectedRequestsSent)
	// The runner counts per dialog; a step without @dialog runs on the
	// active one.
	scope := step.Dialog
	if scope == "" {
		scope = c.dialogs.ActiveName()
	}

	for {
		c.mu.Lock()
		var pt pendingTransaction
		var found bool
		var txKey string

		forked := step.Branch != "" && pairedMethod == "INVITE" && step.StatusCode >= 200 && step.StatusCode < 300
		switch {
		case forked && c.acceptedByOrdinal(scope, step.ExpectedRequestOrdinal, step.Branch, &pt):
			// A forked 2xx: the INVITE's transaction is already answered.
			c.mu.Unlock()
			if err := pt.tx.Err(); err != nil {
				return pendingTransaction{}, "", fmt.Errorf("diago %q: a 2xx on @branch %s: the INVITE's transaction ended (Timer L, 64*T1 after its first 2xx): %w", d.name, step.Branch, err)
			}
			return pt, "", nil
		case paired && len(c.inboundIn(pairedMethod, scope)) < wantSeen:
			// Not all arrived yet.
		case paired && c.pendingByOrdinal(pairedMethod, scope, step.ExpectedRequestOrdinal, &pt):
			txKey, found = pairedMethod, true
		case len(c.pendingTx) == 1:
			for k := range c.pendingTx {
				pt, found = c.topPendingTx(k)
				txKey = k
			}
		default:
			for _, m := range candidates {
				if v, ok := c.topPendingTx(m); ok {
					pt = v
					txKey = m
					found = true
					break
				}
			}
		}
		// A final response claims the transaction under the same lock.
		if found && step.StatusCode >= 200 {
			c.removePendingTx(txKey, pt.tx)
			if pt.req != nil && pt.req.IsInvite() && step.StatusCode < 300 && step.Branch != "" {
				if c.accepted == nil {
					c.accepted = make(map[string]acceptedTx)
				}
				kept := pt
				kept.done = nil // released by this 2xx
				c.accepted[scope] = acceptedTx{pt: kept, branch: step.Branch}
			}
		}
		c.mu.Unlock()

		if found {
			return pt, txKey, nil
		}

		select {
		case <-c.pendingTxNotify:
			continue
		case <-deadline.C:
			return pendingTransaction{}, "", fmt.Errorf("diago %q: no pending transaction to respond to (status=%d)", d.name, step.StatusCode)
		case <-ctx.Done():
			return pendingTransaction{}, "", ctx.Err()
		}
	}
}

// reasonPhrases are the standard reason phrases of the status codes a
// scenario sends without one.
// reasonPhrases is the IANA SIP response code registry.
var reasonPhrases = map[int]string{
	100: "Trying",
	180: "Ringing",
	181: "Call Is Being Forwarded",
	182: "Queued",
	183: "Session Progress",
	199: "Early Dialog Terminated",
	200: "OK",
	202: "Accepted",
	204: "No Notification",
	300: "Multiple Choices",
	301: "Moved Permanently",
	302: "Moved Temporarily",
	305: "Use Proxy",
	380: "Alternative Service",
	400: "Bad Request",
	401: "Unauthorized",
	402: "Payment Required",
	403: "Forbidden",
	404: "Not Found",
	405: "Method Not Allowed",
	406: "Not Acceptable",
	407: "Proxy Authentication Required",
	408: "Request Timeout",
	410: "Gone",
	412: "Conditional Request Failed",
	413: "Request Entity Too Large",
	414: "Request-URI Too Long",
	415: "Unsupported Media Type",
	416: "Unsupported URI Scheme",
	417: "Unknown Resource-Priority",
	420: "Bad Extension",
	421: "Extension Required",
	422: "Session Interval Too Small",
	423: "Interval Too Brief",
	424: "Bad Location Information",
	425: "Bad Alert Message",
	428: "Use Identity Header",
	429: "Provide Referrer Identity",
	430: "Flow Failed",
	433: "Anonymity Disallowed",
	436: "Bad Identity Info",
	437: "Unsupported Credential",
	438: "Invalid Identity Header",
	439: "First Hop Lacks Outbound Support",
	440: "Max-Breadth Exceeded",
	469: "Bad Info Package",
	470: "Consent Needed",
	480: "Temporarily Unavailable",
	481: "Call/Transaction Does Not Exist",
	482: "Loop Detected",
	483: "Too Many Hops",
	484: "Address Incomplete",
	485: "Ambiguous",
	486: "Busy Here",
	487: "Request Terminated",
	488: "Not Acceptable Here",
	489: "Bad Event",
	491: "Request Pending",
	493: "Undecipherable",
	494: "Security Agreement Required",
	500: "Server Internal Error",
	501: "Not Implemented",
	502: "Bad Gateway",
	503: "Service Unavailable",
	504: "Server Time-out",
	505: "Version Not Supported",
	513: "Message Too Large",
	555: "Push Notification Service Not Supported",
	580: "Precondition Failure",
	600: "Busy Everywhere",
	603: "Decline",
	604: "Does Not Exist Anywhere",
	606: "Not Acceptable",
	607: "Unwanted",
	608: "Rejected",
}

// reasonPhrase returns a standard SIP reason phrase for a status code.
func reasonPhrase(code int) string {
	if r, ok := reasonPhrases[code]; ok {
		return r
	}
	return "Unknown"
}
