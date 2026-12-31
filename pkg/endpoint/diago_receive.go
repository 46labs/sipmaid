package endpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// pendingMsgsLimit caps the rejected-but-valid retention buffer so a
// degenerate scenario cannot grow it without bound. 100 messages is
// well beyond any realistic call-flow depth (a forked call with N
// branches × a few messages each is still well under); overflow drops
// the oldest entry with a log line.
const pendingMsgsLimit = 100

// pendingTransaction stores a server transaction and its original request
// so that a subsequent Send(response) can build and send the response.
// The done channel is closed after a final response (2xx+) is sent, which
// unblocks the sipgo request handler and allows TerminateGracefully to run.
type pendingTransaction struct {
	tx     sip.ServerTransaction
	req    *sip.Request
	done   chan struct{}
	dialog *dialog.State // UAS-side originating dialog, captured at request receipt
	// overlap marks a re-INVITE that arrived while another inbound one
	// owned the update: its final changes no dialog state.
	overlap bool
	// unanswerable is why an initial INVITE's offer carries no codec this
	// participant has, "" when it carries one: a response answering it
	// fails rather than sending an answer the offer did not allow.
	unanswerable string
	// received is when the request arrived (Session.UnansweredSince).
	received time.Time
}

// handleRequest is the server handler for every method but ACK. It stores
// the pending transaction and notifies the incoming channel, then blocks
// until a final response is sent: sipgo calls tx.TerminateGracefully() after
// the handler returns, so returning before a final response (2xx+) is sent
// would terminate the transaction immediately.
func (d *Diago) handleRequest(ctx context.Context, req *sip.Request, tx sip.ServerTransaction) {
	done := make(chan struct{})
	method := string(req.Method)

	// The dialog is captured at receipt, so a later SetDialog cannot
	// misroute the UAS-side EventAnswerSent or EventByeOKSent. The call is
	// resolved by Call-ID: currentCall on the functional path, while on the
	// benchmark path an initial INVITE for an unknown Call-ID creates one.
	var c *call
	if oc, ok := d.callByID(msgCallID(req)); ok {
		c = oc
	} else if method == "INVITE" && d.onNewCall != nil && !hasToTag(req) {
		// UAS server mode: an inbound initial INVITE with no registered
		// call server-creates one and runs the responder for it.
		c = d.serverCreateCall(req)
	} else {
		c = d.current()
		if hasToTag(req) && !ownsCallID(c.dialogs, msgCallID(req)) {
			d.rejectForeign(c, req, tx)
			return
		}
	}
	c.mu.Lock()
	originDialog := inboundDialog(c.dialogs, req)
	c.mu.Unlock()
	d.captureSIPMessage(captureDirectionInbound, req)
	if status, ok := d.autoOptions(req); ok {
		d.answerOptions(ctx, c, req, tx, status)
		return
	}

	// The SDP role is checked on originDialog before the method's own
	// transitions, so EventInviteReceived and EventReInviteReceived see the
	// O/A state it sets; an invalid role with a body logs
	// EventSdpRoleViolation. The role rides incomingMsg, so matchMsg applies
	// RemoteSDP against the state before this request without racing
	// MonitorBackground.
	//
	// A re-INVITE that overlaps an open inbound one (RFC 3261 §14.2)
	// must not touch the open one's offer/answer state. sipgo runs
	// each request on its own goroutine, so the pair is classified
	// under reinviteMu, held until the transaction is published, and
	// by CSeq rather than arrival: see classifyReInvite.
	reinvite := req.IsInvite() && hasToTag(req)
	// The initial ACK and a re-INVITE right after it run on separate
	// goroutines: let the ACK leave Answering first, or this reads as an
	// initial INVITE. Bounded for a peer that never ACKs.
	if reinvite && originDialog != nil && originDialog.CurrentPhase() == dialog.PhaseAnswering {
		waitCtx, cancelWait := context.WithTimeout(ctx, time.Second)
		_ = originDialog.WaitForCondition(waitCtx, func() bool {
			return originDialog.CurrentPhase() != dialog.PhaseAnswering
		})
		cancelWait()
	}
	var laterOverlap bool
	if reinvite {
		c.reinviteMu.Lock()
		laterOverlap = d.classifyReInvite(c, originDialog, cseqNo(req))
	}
	// @session.refresh answer: snapshot the dialog before this request
	// changes it, and hold offerMu until its ownership is taken, so no
	// outbound offer starts in between (refresh.go).
	var candidate refreshCandidate
	refreshCheck := d.refreshes.Load() && !laterOverlap && (req.Method == sip.INVITE || req.Method == sip.UPDATE) &&
		inDialog(originDialog, req)
	if refreshCheck {
		c.offerMu.Lock()
		candidate = refreshSnapshot(c, originDialog)
		candidate.noMux = !d.cfg.RTCPMux
	}
	inboundRole := SDPRoleNone
	if !laterOverlap {
		// An offer in a request this side may yet reject: a 3xx-6xx to it
		// rolls the offer back (respondOp.transitionOffer), as the UAC
		// does on receiving one, so a retry's offer is a fresh one.
		reqSDP := sdpFromMessage(req.ContentType(), req.Body())
		if originDialog != nil && len(reqSDP) > 0 &&
			(req.Method == sip.INVITE || req.Method == sip.UPDATE || req.Method == sip.PRACK) &&
			SDPRoleFor(DirectionInbound, method, 0, originDialog.OfferState(), originDialog.InviteOACompleted()) == SDPRoleOffer {
			originDialog.SnapshotOfferForTransaction(cseqNo(req), method)
		}
		inboundRole = applyInboundSDPRole(originDialog, DirectionInbound, method, 0, reqSDP)
		// A body the role table refused (an UPDATE offer while the
		// re-INVITE's is open) is not what the next answer answers.
		if inboundRole != SDPRoleInvalid {
			d.noteInboundSDP(c, originDialog, reqSDP, req.IsInvite() && !reinvite)
		}
		d.checkICERestart(c, inboundRole, reqSDP)
		// A re-INVITE's offer negotiates on a fork (see exchange), as does
		// an initial INVITE's once RTP is armed: a new dialog on a call
		// with media (a transfer's INVITE) moves the call's one stream to
		// it.
		newDialog := req.IsInvite() && !reinvite && c.media.load().rtp != nil
		if (reinvite || newDialog) && inboundRole == SDPRoleOffer && len(reqSDP) > 0 {
			d.openAnswerExchange(c, originDialog, cseqNo(req), dialog.RoleUAS, reqSDP, newDialog)
		}
	}

	// Apply an inbound INVITE offer to the media session here, in the
	// receive handler, rather than in matchMsg. matchMsg only runs for
	// messages a step Expects, and the runner does not expect a request
	// on the receiving side when both endpoints are controlled
	// (executeSend sends and returns), so a two-party media scenario
	// left the receiver with no remote address and initRTP armed
	// nothing on the ACK. Doing it here covers every inbound INVITE,
	// and it is the ONLY writer for inbound INVITE requests (the
	// corresponding matchMsg call is gone), so SetRemoteAddr has one
	// writer rather than two goroutines.
	//
	// This MUST complete before pendingTx is published below: once the
	// transaction is visible, a step goroutine can send the final
	// response and the peer's ACK can reach OnAck → initRTP, which
	// returns permanently when the remote address is still unset.
	// Publishing first left early-offer two-party media failing
	// intermittently.
	var unanswerable string
	if req.Method == sip.INVITE && c.mediaSession() != nil && inboundRole != SDPRoleInvalid && !laterOverlap {
		if body := sdpFromMessage(req.ContentType(), req.Body()); len(body) > 0 {
			preInitRTP := c.media.load().rtp == nil
			// Apply to the media session for an INITIAL INVITE only
			// (no To-tag). A peer can send an in-dialog re-INVITE
			// immediately after its ACK, and sipgo dispatches the two
			// on separate goroutines, so this handler can still see
			// rtpSess == nil while OnAck is inside initRTP. Applying
			// there would race MonitorBackground on the MediaSession
			// and could arm RTP from the renegotiation offer instead
			// of the completed initial exchange.
			//
			// Re-INVITE bodies are still LATCHED below: they are not
			// applied to the media session (they never were
			// post-ACK), but NegotiatedSDP must track the newest
			// body or media assertions for codec/SRTP/crypto would
			// evaluate the initial offer after a renegotiation.
			applyToSession := preInitRTP && !hasToTag(req)
			// Latch as negotiated state only when the offer was
			// accepted. A malformed or no-common-codec offer that
			// RemoteSDP rejected must not surface through
			// NegotiatedSDP, or media assertions (srtp,
			// rtcp_mux_negotiated) would pass on an offer the media
			// session never took. Post-init bodies are captured for
			// assertion replay as before, since no apply is attempted.
			applied := !applyToSession
			if applyToSession {
				// We answer: controlled agent, DTLS client. On an
				// error the media session is deliberately NOT reset.
				// RemoteSDP is not transactional in diago: it can
				// set Raddr before returning an error. But the
				// error does not reliably mean "unusable": an RTP/SAVP
				// offer returns "no context is created" while the
				// session remains usable once the SRTP context is
				// built, which is how SDES-SRTP calls work today
				// (TestDiagoSDESSRTP arms RTP after exactly this
				// error). The negotiated-state gate below is the part
				// that matters: a body the session refused must not
				// be reported as negotiated.
				// diago counts telephone-event as a codec in common, so it
				// takes an offer this side cannot answer with audio.
				c.media.do(func() { unanswerable = noCommonCodec(c.media.load().sess, body) })
				if err := d.applyRemoteSDP(c, body, true, false); err != nil {
					log.Printf("diago %q: parse remote SDP from INVITE: %v", d.name, err)
				} else {
					applied = true
				}
			}
			if applied {
				c.mu.Lock()
				c.negotiatedSDP = body
				c.mu.Unlock()
			}
		}
	}

	// Fire UAS-side FSM events on the originating dialog. These are
	// the receive-side mirror of the UAC events fired in
	// sendRequest's fireOnSent.
	d.fireOnRequest(c, originDialog, req, laterOverlap)

	auto := false
	if refreshCheck {
		auto = candidate.refresh(method, inboundRole, len(req.Body()) == 0, sdpFromMessage(req.ContentType(), req.Body()))
		c.offerMu.Unlock()
	}

	// sipgo's INVITE server transaction answers a CANCEL and takes a non-2xx
	// ACK itself, passing neither to the server handlers: the OnCancel hook
	// and drainFailureAcks surface them to steps. The hook goes on before the
	// transaction is published, as a step's provisional lets the peer CANCEL
	// and sipgo reads the hook when the CANCEL arrives.
	if req.IsInvite() {
		if !tx.OnCancel(func(cancelReq *sip.Request) { d.onCancel(c, originDialog, cancelReq) }) {
			log.Printf("diago %q: %s CSeq %d was cancelled before its CANCEL could be observed", d.name, method, cseqNo(req))
		}
		// With no non-2xx ACK the handler waits for ctx: the UAS keeps the
		// transaction until the ACK or Timer H.
		go d.drainFailureAcks(ctx, tx, done)
	}

	// Publish the transaction only now: the FSM events above (re-INVITE
	// ownership above all) must land before a step can respond to it.
	// A refresh answered here is kept from steps and request ordinals.
	pt := pendingTransaction{tx: tx, req: req, done: done, dialog: originDialog, overlap: laterOverlap, unanswerable: unanswerable, received: time.Now()}
	c.mu.Lock()
	entry := d.inboundLog(req)
	entry.Auto = auto
	c.logMessage(entry)
	if auto {
		// Under the lock that logs it, so AutoAnswered waits for it.
		c.autoInFlight++
	} else {
		c.pendingTx[method] = append(c.pendingTx[method], pt)
		c.noteInbound(method, inboundReq{callID: msgCallID(req), cseq: cseqNo(req), dialog: forkParentName(originDialog)})
	}
	c.mu.Unlock()
	if reinvite {
		c.reinviteMu.Unlock()
	}
	if auto {
		go d.answerRefresh(ctx, c, pt, method)
	} else {
		// Wake any waitForPendingTx blocked for this call (event-driven,
		// not a poll). Non-blocking: a full buffer already means "re-check".
		trySend(c.pendingTxNotify, struct{}{})
	}

	if !auto {
		d.resolveInboundCall(msgCallID(req)).incoming <- incomingMsg{
			request: req,
			tx:      tx,
			sdpRole: inboundRole,
		}
	}

	// Block until the final response is sent (or context cancelled).
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// fireOnRequest fires the UAS-side FSM events of an inbound request on the
// dialog it arrived on: the receive-side mirror of fireOnSent. laterOverlap
// marks a re-INVITE overlapping an open inbound one (classifyReInvite).
func (d *Diago) fireOnRequest(c *call, ds *dialog.State, req *sip.Request, laterOverlap bool) {
	switch req.Method {
	case sip.INVITE:
		// Every new INVITE opens a fresh O/A cycle, so a 2xx or 18x
		// without an offer can again be a delayed-offer answer. A
		// re-INVITE overlapping an open one (RFC 3261 §14.2) opens none:
		// the marker still describes the open one.
		phase := ds.CurrentPhase()
		if !laterOverlap {
			ds.SetInviteOACompleted(false)
		}
		// Distinguish initial INVITE from re-INVITE by the dialog
		// phase at receipt time:
		//   - PhaseInit       → initial INVITE → EventInviteReceived → Ringing
		//   - PhaseAnswered   → re-INVITE in established dialog → EventReInviteReceived → Updating
		//   - PhaseHeld       → re-INVITE on a held dialog       → EventReInviteReceived → Updating
		//   - PhaseUpdating   → a re-INVITE sent before the one that opened it
		//     (see classifyReInvite) takes ownership; a later one changes nothing
		//   - other phases    → swallowed (transitionOn no-op)
		// The Updating side also sets updatingDirection=UAS so
		// the response handler can pick the right reject path
		// vs. crossing-re-INVITE 491 (RFC 3261 §14.2 glare).
		switch {
		case laterOverlap:
		case phase == dialog.PhaseAnswered || phase == dialog.PhaseHeld || (hasToTag(req) && phase == dialog.PhaseUpdating):
			_ = ds.EnterUpdate(dialog.EventReInviteReceived, cseqNo(req))
		default:
			// Initial INVITE: clear any prior fork-group routing
			// state on this parent ALIAS before a new fork group
			// forms (idempotent no-op when none exists). Use
			// ActiveName() — the map alias — NOT ds.Name,
			// because Promote rebinds dialogs[alias] = sibling
			// branch whose Name is "alias#tag"; resetting by the
			// branch's Name leaves the alias's stale primaryTag /
			// labelToTag / branchOrder in place.
			c.dialogs.ResetForkGroup(c.dialogs.ActiveName())
			// Capture request-derived identity (Call-ID, peer
			// From-tag, peer Contact, Record-Route) so a later
			// UAS-originated in-dialog request (BYE/REFER/re-INVITE)
			// can build with correct dialog context. Established
			// flips at 2xx send.
			captureDialogStateFromRequest(ds, req)
			transitionOn(ds, dialog.EventInviteReceived)
			// A To-tagged INVITE lands here too (one that crosses a BYE):
			// only a new call turns holds back on.
			if !hasToTag(req) {
				c.reopenHolds()
			}
		}

		// STIR/SHAKEN: if verification is configured, decode and
		// verify the Identity header. Verification result is stored
		// on the endpoint for later assertion evaluation; failure
		// does NOT block the call here — the runner decides what to
		// do based on @assert.identity.* rules.
		if d.stirTrustAnchors != nil {
			if idHdr := req.GetHeader("Identity"); idHdr != nil {
				d.verifyIdentityHeader(c, req, idHdr.Value())
			} else {
				c.mu.Lock()
				c.lastReceivedSTIR = &types.STIRResult{Error: errors.New("no Identity header on INVITE")}
				c.mu.Unlock()
			}
		}
	case sip.BYE:
		transitionOn(ds, dialog.EventByeReceived)
		c.endCallHolds()
	case sip.REFER:
		// The subscription is created on sending the 2xx, not here, so
		// a rejected REFER leaves none behind.
		ds.LogEvent(dialog.EventReferReceived)
	case sip.NOTIFY:
		// Logged, with the event its sipfrag body names.
		ds.LogEvent(dialog.EventNotifyReceived)
		if ev := sipfragEventFromBody(req.Body()); ev != "" {
			ds.LogEvent(ev)
		}
		// Matched to a subscription by its Event header (RFC 3515
		// §2.4.6, Event: refer;id=<refer-cseq>; RFC 6665 §4.1.3). Its
		// state follows Subscription-State and its last status the
		// sipfrag body, not the transport 2xx. A NOTIFY matching none is
		// only logged: the 481 is the scenario's to script.
		routeInboundNotifyToSubscription(ds, req)
	case sip.PRACK:
		ds.LogEvent(dialog.EventPrackReceived)
		// RFC 3262 §7.2: all of RAck (rseq cseq method) must match the
		// reliable 1xx sent. A mismatch logs EventPrackRAckMismatch;
		// the 481 is the scenario's to script.
		if rseq, cseq, method, ok := parseRAckHeader(req); ok {
			outRseq, outCseq, outMethod := ds.LastSentReliableProvisional()
			if outRseq != 0 && (rseq != outRseq || cseq != outCseq || method != outMethod) {
				ds.LogEvent(dialog.EventPrackRAckMismatch)
			}
		}
	case sip.UPDATE:
		// RFC 3311 §5.1: an UPDATE is legal after the first 1xx or in a
		// confirmed dialog (phaseAtLeastAnswered). An earlier one logs
		// EventUpdateRejected; the 481 is the scenario's to script.
		updateAllowed := ds.HasFirstProvisional() ||
			phaseAtLeastAnswered(ds.CurrentPhase())
		if updateAllowed {
			ds.LogEvent(dialog.EventUpdateReceived)
		} else {
			ds.LogEvent(dialog.EventUpdateRejected)
		}
	}
}

// onCancel observes a CANCEL of the INVITE transaction received on ds. sipgo's
// transaction layer absorbs it (auto-200 to CANCEL, never server.OnCancel for
// a matched INVITE), so it is logged and queued here for a `DUT->>UAS: CANCEL`
// step to match.
func (d *Diago) onCancel(c *call, ds *dialog.State, cancelReq *sip.Request) {
	// Attribute the CANCEL to the call that owns THIS INVITE (c,
	// captured at receipt), not resolveInboundCall's currentCall
	// fallback. Endpoints are shared across scenarios, so a stale
	// INVITE tx firing late would otherwise log the CANCEL against
	// whatever scenario is now current — a cross-scenario false
	// positive in the audit.
	c.mu.Lock()
	c.logMessage(d.inboundLog(cancelReq))
	c.cancels = append(c.cancels, observedCancel{req: cancelReq, dialog: forkParentName(ds)})
	c.mu.Unlock()
	trySend(c.pendingTxNotify, struct{}{})
	d.captureLastReceivedOn(c, msgCallID(cancelReq), cancelReq, nil)
	d.captureSIPMessage(captureDirectionInbound, cancelReq)
	// PhaseCancelling, not a terminal phase: the INVITE's 2xx can still
	// beat the CANCEL (RFC 3261 §9.2).
	transitionOn(ds, dialog.EventCancelReceived)
	c.endCallHolds()
	// The resolved call's incoming is buffered (100). Non-blocking send is the
	// safe choice — blocking here would wedge sipgo's
	// transaction goroutine, breaking subsequent message
	// dispatch. Drop with a log if the buffer is full.
	if !trySend(c.incoming, incomingMsg{request: cancelReq}) {
		log.Printf("diago %q: dropped CANCEL observation, incoming channel full", d.name)
	}
}

// drainFailureAcks surfaces the ACK to a non-2xx final of an INVITE: sipgo's
// INVITE server tx consumes it at the transaction layer (server_input_ack →
// inviteStateConfirmed) and never calls server.OnAck, which fires only for an
// ACK to a 2xx. done is closed once it arrives so handleRequest can return.
func (d *Diago) drainFailureAcks(ctx context.Context, tx sip.ServerTransaction, done chan struct{}) {
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case ack, ok := <-tx.Acks():
			if !ok {
				return
			}
			ackCall := d.resolveInboundCall(msgCallID(ack))
			ackCall.mu.Lock()
			ackCall.logMessage(d.inboundLog(ack))
			ackCall.mu.Unlock()
			d.captureLastReceived(ack, nil)
			d.captureSIPMessage(captureDirectionInbound, ack)
			if !trySend(ackCall.incoming, incomingMsg{request: ack, failureAck: true}) {
				log.Printf("diago %q: dropped ACK observation, incoming channel full", d.name)
			}
			ackCall.ackHandled(requestCopyOf(ack))
			// Close done so the OnInvite handler can return
			// and sipgo's TerminateGracefully can run. The
			// 4xx-6xx response path defers this close to here
			// so the ACK doesn't get absorbed into a
			// prematurely-terminated tx.
			select {
			case <-done: // already closed
			default:
				close(done)
			}
			return
		}
	}
}

// ACK is special: sipgo does not create a server transaction for it
// (tx is nil), so it does not need blocking. We initialize RTP here
// immediately so media is ready regardless of whether the test
// explicitly expects ACK.
func (d *Diago) handleAck(req *sip.Request, tx sip.ServerTransaction) {
	ackCall := d.resolveInboundCall(msgCallID(req))
	defer ackCall.ackHandled(requestCopyOf(req))
	if d.repeatedAck(ackCall, req) {
		d.dropRetransmit(ackCall, req)
		return
	}
	d.captureSIPMessage(captureDirectionInbound, req)
	if _, registered := d.callByID(msgCallID(req)); !registered && !ownsCallID(ackCall.dialogs, msgCallID(req)) {
		// Another call's ACK: logged Auto and dropped; an ACK gets no response.
		entry := d.inboundLog(req)
		entry.Auto = true
		ackCall.mu.Lock()
		ackCall.logMessage(entry)
		ackCall.mu.Unlock()
		return
	}
	ackCall.mu.Lock()
	ackCall.logMessage(d.inboundLog(req))
	// Look up the originDialog for this ACK by (Call-ID, CSeq)
	// — populated at sendResponse 2xx-INVITE time. Pop it out
	// of the map so the same key can't satisfy a future ACK.
	// The ACK echoes the 2xx's To-tag; include it in the key so a
	// forked ACK routes to the answered branch. Non-forked: this
	// is sipgo's per-call uuid tag.
	key := inviteAckKey{callID: msgCallID(req), cseq: cseqNo(req), localTag: tagOf(req.To())}
	ackDialog := ackCall.inviteAckRouting[key]
	delete(ackCall.inviteAckRouting, key)
	// Kept for the call: a repeated ACK is the refresh's too. No step
	// reads the ACK to an auto-answered refresh.
	autoAck := ackCall.autoAcks[key]
	if autoAck {
		ackCall.msgLog[len(ackCall.msgLog)-1].Auto = true
	}
	ackCall.mu.Unlock()

	// EventAckReceived (PhaseAnswering to PhaseAnswered) fires below, once
	// RTP is armed, so a re-INVITE waiting for the dialog to leave
	// PhaseAnswering finds media ready; in any other phase it is a no-op.

	ackOwner := d.resolveInboundCall(msgCallID(req))

	// Delayed-offer answer (RFC 3261 §13.2.1): when the 2xx carried
	// the offer, the answer rides this ACK. Role classification and
	// RemoteSDP must both run BEFORE initRTP:
	//
	//   - initRTP returns early while mediaSess.Raddr.IP is nil,
	//     which is exactly this side's state after a bodyless
	//     INVITE, so without the apply no RTP session ever arms.
	//   - MonitorBackground is started BY initRTP, so applying here
	//     has no concurrent reader of Raddr — this is the race-safe
	//     window for SetRemoteAddr.
	//
	// negotiatedSDP is latched here rather than left to matchMsg:
	// executeSend sends from a controlled endpoint and returns
	// without expecting on the receiver, so a request step between
	// two controlled endpoints never drives the receiver's matchMsg
	// and RemoteNegotiatedSDP would stay empty on the answering side.
	if ackDialog != nil {
		// An ACK's SDP answers only an offer its own 2xx carried (RFC
		// 3261 §13.2.1). With RTP armed it goes to the exchange.
		ackCSeq := cseqNo(req)
		owed := ackDialog.TakeOfferIn2xx(ackCSeq)
		body := sdpFromMessage(req.ContentType(), req.Body())
		var answer []byte
		switch {
		case len(body) > 0 && !owed:
			log.Printf("diago %q: ACK CSeq %d carries SDP its 2xx asked for no answer to; ignored", d.name, ackCSeq)
		case len(body) > 0 && applyInboundSDPRole(ackDialog, DirectionInbound, "ACK", 0, body) == SDPRoleAnswer:
			answer = body
			d.checkICERestart(ackOwner, SDPRoleAnswer, answer)
		}
		open, record := d.commitOnAnswer(ackOwner, ackDialog, ackCSeq, dialog.RoleUAS, answer)
		armed := ackOwner.media.load().rtp != nil
		if answer != nil && !open && ackOwner.mediaSession() != nil {
			// No exchange: applied in place before RTP arms, recorded
			// only after. No WebRTC leg starts here (see the spec); a plain
			// ICE leg does, as the offerer that controls.
			record = true
			if !armed {
				plainICE := ackOwner.webrtc != nil && ackOwner.webrtc.plain
				if err := d.applyRemoteSDP(ackOwner, body, plainICE, true); err != nil {
					log.Printf("diago %q: parse remote SDP from ACK: %v", d.name, err)
					record = false
				}
			}
		}
		if record {
			ackOwner.mu.Lock()
			ackOwner.negotiatedSDP = body
			ackOwner.mu.Unlock()
		}
		// A re-INVITE's unanswered 2xx offer leaves the session as it was.
		if owed && len(body) == 0 && armed {
			ackDialog.SetOfferState(dialog.OfferNone)
		}
		// The offer/answer cycle for this INVITE is closed, so the
		// snapshot taken when the 2xx went out (diago.go sendResponse)
		// is spent. Nothing else clears it: ClearOfferSnapshot and
		// RollbackOfferIfPending are only reached on the
		// response-RECEIPT path, so a UAS that snapshots while
		// sending a 2xx would otherwise keep a valid
		// (cseq, "INVITE") snapshot indefinitely — available to roll
		// back an unrelated later transaction that reuses the number.
		ackDialog.ClearOfferSnapshot(ackCSeq, string(sip.INVITE))
	}

	d.initRTP(ackOwner)
	if ackDialog != nil && ackDialog.CurrentPhase() == dialog.PhaseAnswering {
		transitionOn(ackDialog, dialog.EventAckReceived)
	}
	if !autoAck {
		ackOwner.incoming <- incomingMsg{
			request: req,
			tx:      tx,
		}
	}
}

// transitionOn applies an FSM event to the SPECIFIED dialog state.
// Errors from Transition (invalid-event-for-current-phase) are
// intentionally swallowed: these can happen for transient/duplicate
// events (e.g., two 1xx responses on the same INVITE; a 487 after the
// send-side EventCancelled already terminated the dialog) and are not
// test failures. The FSM is a best-effort progression record exposed via
// result.DialogTransitions.
//
// The state pointer must be captured at send time, NOT looked up via
// dialogs.Active() at callback time: response handling is async, so a
// later SetDialog() could route the event to the wrong dialog otherwise.
func transitionOn(ds *dialog.State, event dialog.Event) {
	if ds == nil {
		return
	}
	_ = ds.Transition(event)
}

// classifyReInvite reports whether an inbound re-INVITE overlaps a later
// one already open, so it must change nothing; an earlier one restores the
// update's O/A snapshot and takes over. Runs under c.reinviteMu.
func (d *Diago) classifyReInvite(c *call, ds *dialog.State, cseq uint32) (laterOverlap bool) {
	if ds == nil {
		return false
	}
	dir, owner := ds.UpdateOwner()
	switch {
	case dir == dialog.RoleUAS && owner != 0 && cseq > owner:
		return true
	case dir == dialog.RoleUAS && owner != 0 && cseq < owner:
		if snap, ok := c.reinviteSnaps[ds]; ok {
			d.restoreReInviteSnapshot(c, ds, snap)
		}
		// The displaced owner, already published, is now the overlap, and
		// its fork is not the one the 2xx answers.
		d.dropExchange(c, ds, owner, dialog.RoleUAS)
		c.mu.Lock()
		for i, pt := range c.pendingTx[string(sip.INVITE)] {
			if pt.dialog == ds && cseqNo(pt.req) == owner {
				c.pendingTx[string(sip.INVITE)][i].overlap = true
			}
		}
		c.mu.Unlock()
	case dir == dialog.RoleNone:
		if c.reinviteSnaps == nil {
			c.reinviteSnaps = make(map[*dialog.State]reinviteSnapshot)
		}
		c.reinviteSnaps[ds] = d.reInviteSnapshot(c, ds)
	}
	return false
}

// endReInvite drops the snapshot of ds's inbound update once its owner has
// a final, restoring it first when the re-INVITE failed.
func (d *Diago) endReInvite(c *call, ds *dialog.State, restore bool) {
	c.reinviteMu.Lock()
	defer c.reinviteMu.Unlock()
	snap, ok := c.reinviteSnaps[ds]
	if !ok {
		return
	}
	delete(c.reinviteSnaps, ds)
	if restore {
		d.restoreReInviteSnapshot(c, ds, snap)
	}
}

// reinviteSnapshot is the offer/answer state an inbound re-INVITE changes
// before its transaction is published.
type reinviteSnapshot struct {
	offer               dialog.OfferState
	oaCompleted         bool
	inbound, inboundAny []byte
	hadInbound, hadAny  bool
	negotiated          []byte
}

func (d *Diago) reInviteSnapshot(c *call, ds *dialog.State) reinviteSnapshot {
	snap := reinviteSnapshot{offer: ds.OfferState(), oaCompleted: ds.InviteOACompleted()}
	c.media.do(func() {
		snap.inbound, snap.hadInbound = c.media.inbound[ds]
		snap.inboundAny, snap.hadAny = c.media.inbound[nil]
	})
	c.mu.Lock()
	snap.negotiated = c.negotiatedSDP
	c.mu.Unlock()
	return snap
}

func (d *Diago) restoreReInviteSnapshot(c *call, ds *dialog.State, snap reinviteSnapshot) {
	ds.SetOfferState(snap.offer)
	ds.SetInviteOACompleted(snap.oaCompleted)
	// The call-wide entries (inboundSDP[nil], negotiatedSDP) are restored
	// only while they still hold this dialog's rejected body: another
	// dialog may have written newer SDP since.
	var rejected []byte
	c.media.do(func() {
		in := c.media.inbound
		rejected = in[ds]
		restore := func(key *dialog.State, body []byte, had bool) {
			if had {
				in[key] = body
			} else {
				delete(in, key)
			}
		}
		if in != nil {
			restore(ds, snap.inbound, snap.hadInbound)
			if bytes.Equal(in[nil], rejected) {
				restore(nil, snap.inboundAny, snap.hadAny)
			}
		}
	})
	c.mu.Lock()
	if bytes.Equal(c.negotiatedSDP, rejected) {
		c.negotiatedSDP = snap.negotiated
	}
	c.mu.Unlock()
}

// routeInboundNotifyToSubscription dispatches an inbound NOTIFY to a
// Subscription on the dialog and updates its state per the request's
// headers. Matching is RFC 6665 §4.1.3 in-dialog
// (same Call-ID/From-tag/To-tag + matching Event header); the Event
// header's id parameter (RFC 3515 §2.4.6) disambiguates multiple
// REFERs on one dialog. When id is absent, the dialog must have
// exactly one open subscription of the named event to match.
//
// Mismatch is silently observed (no state change); the test author's
// scenario decides whether to script a 481.
func routeInboundNotifyToSubscription(ds *dialog.State, req *sip.Request) {
	if ds == nil || req == nil {
		return
	}
	eventHdr := req.GetHeader("Event")
	if eventHdr == nil {
		return
	}
	event, id, ok := parseEventHeader(eventHdr.Value())
	if !ok {
		return
	}
	var sub *dialog.Subscription
	if id != 0 {
		sub = ds.FindSubscription(event, id)
	} else {
		// id absent: match if exactly one open subscription of this
		// event exists. RFC 3515 says id is only mandatory on the
		// second-and-later REFERs in a dialog; for the first/only
		// REFER an unlabeled NOTIFY is RFC-legal.
		var open []dialog.Subscription
		for _, s := range ds.Subscriptions() {
			if s.Event == event && s.IsOpen() {
				open = append(open, s)
			}
		}
		if len(open) == 1 {
			sub = ds.FindSubscription(open[0].Event, open[0].ReferCSeq)
		}
	}
	if sub == nil {
		return
	}
	// Update LastNotifyStatus from sipfrag body (NOT transport 2xx).
	if status := sipfragStatus(req.Body()); status > 0 {
		ds.SetSubscriptionLastNotifyStatus(sub.Event, sub.ReferCSeq, status)
	}
	// Update RFC state from Subscription-State header.
	stateHdr := req.GetHeader("Subscription-State")
	if stateHdr == nil {
		return
	}
	token, reason, ok := parseSubscriptionStateHeader(stateHdr.Value())
	if !ok {
		return
	}
	next := subscriptionStateFromToken(token)
	// A refer subscription never reopens: once terminated, a NOTIFY
	// claiming another state is ignored.
	if sub.State == dialog.SubscriptionTerminated && next != dialog.SubscriptionTerminated {
		return
	}
	ds.SetSubscriptionState(sub.Event, sub.ReferCSeq, next, reason)
	if next == dialog.SubscriptionTerminated {
		ds.LogEvent(dialog.EventSubscriptionTerminated)
	}
}

// parseEventHeader extracts the event package name and optional id
// parameter from an Event header value per RFC 3265 / RFC 6665. The
// id parameter is RFC 3515 §2.4.6 — mandatory on the second and
// later REFERs in a dialog, carrying the originating REFER's CSeq
// number. Returns (event, id, ok). `event` is the package name
// (e.g. "refer"); `id` is the parsed CSeq, 0 if absent.
func parseEventHeader(value string) (event string, id uint32, ok bool) {
	event, params, ok := headerParams(value)
	if !ok {
		return "", 0, false
	}
	if n, err := strconv.ParseUint(params["id"], 10, 32); err == nil {
		id = uint32(n)
	}
	return event, id, true
}

// parseSubscriptionStateHeader extracts state token + reason param
// from a Subscription-State header value per RFC 6665 §4.1.3.
// Examples: "active", "active;expires=600", "terminated;reason=noresource".
// Returns (stateToken, reason, ok). reason is "" when not present.
func parseSubscriptionStateHeader(value string) (token string, reason string, ok bool) {
	token, params, ok := headerParams(value)
	if !ok {
		return "", "", false
	}
	return strings.ToLower(token), params["reason"], true
}

// subscriptionStateFromToken maps an RFC 6665 §4.1.3 substate token to
// the local SubscriptionState enum. Unknown tokens map to
// SubscriptionAwaitingFirstNotify (the safe no-op).
func subscriptionStateFromToken(token string) dialog.SubscriptionState {
	switch token {
	case "pending":
		return dialog.SubscriptionPending
	case "active":
		return dialog.SubscriptionActive
	case "terminated":
		return dialog.SubscriptionTerminated
	default:
		return dialog.SubscriptionAwaitingFirstNotify
	}
}

// parseRAckHeader parses the RAck header on an inbound PRACK per
// RFC 3262 §7.2:
//
//	RAck = "RAck" HCOLON response-num LWS CSeq-num LWS Method
//
// Returns (rseq, cseq, method, ok). ok=false on missing header or
// malformed value. Method is preserved verbatim, case-sensitive per
// RFC 3262's ABNF.
func parseRAckHeader(req *sip.Request) (rseq, cseq uint32, method string, ok bool) {
	h := req.GetHeader("RAck")
	if h == nil {
		return 0, 0, "", false
	}
	fields := strings.Fields(h.Value())
	if len(fields) != 3 {
		return 0, 0, "", false
	}
	r, err := strconv.ParseUint(fields[0], 10, 32)
	if err != nil {
		return 0, 0, "", false
	}
	c, err := strconv.ParseUint(fields[1], 10, 32)
	if err != nil {
		return 0, 0, "", false
	}
	return uint32(r), uint32(c), fields[2], true
}

// phaseAtLeastAnswered reports whether a phase represents a confirmed
// dialog (answered, hold/resume in flight, mid-renegotiation, or in
// teardown). Used by RFC 3311 §5.1 UPDATE gating: UPDATE is legal in
// any of these phases. Pre-answer phases (Init, Trying, Dialing,
// Ringing, Early, Answering) fail the gate.
func phaseAtLeastAnswered(p dialog.Phase) bool {
	switch p {
	case dialog.PhaseAnswered, dialog.PhaseHeld, dialog.PhaseUpdating, dialog.PhaseEnding:
		return true
	}
	return false
}

// sipfragStatus parses a message/sipfrag body's first status line and
// returns the numeric status code. Body shape per RFC 3420 §2 is a
// SIP message fragment; for refer-event NOTIFYs (RFC 5589 §7) the
// fragment is a status-line: "SIP/2.0 <code> <reason>". Returns 0
// when the body is empty or unparseable.
func sipfragStatus(body []byte) int {
	if len(body) == 0 {
		return 0
	}
	// First line only. Tolerate CRLF or LF.
	line := string(body)
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = line[:i]
	}
	const prefix = "SIP/2.0 "
	if !strings.HasPrefix(line, prefix) {
		return 0
	}
	rest := line[len(prefix):]
	// Code is the first space-separated token.
	sp := strings.IndexByte(rest, ' ')
	if sp < 0 {
		sp = len(rest)
	}
	code, err := strconv.Atoi(rest[:sp])
	if err != nil {
		return 0
	}
	return code
}

// sipfragEventFromBody maps a sipfrag body's status code to the
// corresponding REFER lifecycle event. Returns the
// empty Event for unparseable bodies; caller skips logging.
func sipfragEventFromBody(body []byte) dialog.Event {
	status := sipfragStatus(body)
	switch {
	case status >= 100 && status < 200:
		return dialog.EventReferProgress
	case status >= 200 && status < 300:
		return dialog.EventReferSucceeded
	case status >= 300:
		return dialog.EventReferFailed
	default:
		return ""
	}
}

// captureDialogStateFromRequest mirrors captureDialogState for the
// UAS side, pulling request-derived identity fields off an inbound
// INVITE so a later in-dialog request from this endpoint (UAS-side
// BYE, REFER, re-INVITE) can build with the correct dialog context.
// Established is NOT flipped here — that happens at 2xx send (see
// sendResponse INVITE-2xx block). Routes are stored in arrival order
// per RFC 3261 §12.1.1 (UAS direction); compare captureDialogState
// which reverses for UAC per §12.1.2.
func captureDialogStateFromRequest(ds *dialog.State, req *sip.Request) {
	if ds == nil || req == nil {
		return
	}
	// The UAC's From-tag is the UAS's remote tag, its Contact the target of
	// in-dialog requests, and Record-Route stays in order (RFC 3261 §12.1.1).
	remoteTag, _, remoteURI, routeSet := peerIdentity(req)
	ds.CaptureFromRequest(msgCallID(req), remoteTag, remoteURI, routeSet)
	// The UAS's local URI is the INVITE's To (RFC 3261 §12.1.1): its
	// in-dialog requests carry it as From, whatever their step overrides.
	if to := req.To(); to != nil {
		ds.SetLocalFrom(dialog.FromIdentity{Display: to.DisplayName, URI: to.Address.String()})
	}
	if from := req.From(); from != nil {
		ds.SetRemoteParty(dialog.FromIdentity{Display: from.DisplayName, URI: from.Address.String()})
	}
}

// expectOn waits for a message matching step on call c's inbound queue.
func (d *Diago) expectOn(ctx context.Context, c *call, step types.Step, timeout time.Duration) (types.Step, error) {
	// NewTimer + Stop, not time.After: time.After's timer is not reclaimed
	// until it fires, so a per-call multi-second Expect deadline under high
	// call churn leaves thousands of live timers on the heap. Stop reclaims
	// it the moment the match (or ctx cancel) returns.
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	// Check the CSeq stash first — a prior step may have rejected a
	// status-matching response whose CSeq did not align with that
	// step's expectation. If THIS step is the one that fits, claim
	// it without waiting on the channel.
	if claimed, result, ok := d.claimFromStash(c, step); ok {
		d.noteReceived(c, step, claimed)
		return result, nil
	}

	for {
		select {
		case msg := <-c.incoming:
			matched, stash, result := d.matchMsg(c, msg, step)
			if matched {
				d.noteReceived(c, step, msg)
				return result, nil
			}
			if stash {
				d.stashMessage(c, msg)
			}
			// Message didn't match; keep waiting.

		case <-deadline.C:
			if step.StatusCode > 0 {
				return types.Step{}, fmt.Errorf("diago %q: timeout waiting for status %d after %v",
					d.name, step.StatusCode, timeout)
			}
			return types.Step{}, fmt.Errorf("diago %q: timeout waiting for %s after %v",
				d.name, step.Method, timeout)

		case <-ctx.Done():
			return types.Step{}, ctx.Err()
		}
	}
}

// matchMsg checks if an incoming message matches the expected step.
// It also processes SDP bodies from INVITE requests and 200 OK responses,
// and initializes RTP after receiving ACK.
//
// Return values:
//   - matched: the message satisfies the step; caller treats as success.
//   - stash:   the message did NOT match THIS step but is otherwise a
//     well-formed response (status code matched, CSeq did not). Caller
//     preserves it for a later step rather than discarding.
//   - result:  populated when matched; zero value otherwise.
func (d *Diago) matchMsg(c *call, msg incomingMsg, step types.Step) (matched bool, stash bool, result types.Step) {
	switch {
	case step.StatusCode > 0 && msg.response != nil:
		return d.matchResponse(c, msg, step)
	case msg.request != nil:
		return d.matchRequest(c, msg, step)
	}
	return false, false, types.Step{}
}

// matchResponse is matchMsg for a step expecting a response by status code.
func (d *Diago) matchResponse(c *call, msg incomingMsg, step types.Step) (matched bool, stash bool, result types.Step) {
	// Expecting a response by status code.
	if msg.response.StatusCode != step.StatusCode {
		// Retain instead of drop. Forking proxies (and any
		// peer that fires multiple early-dialog finals back
		// to back) can deliver responses in an order that
		// differs from the script's Expect order; a 180
		// arriving while the current step waits for 200
		// belongs to a later step, not the trash. The
		// retention buffer is bounded by pendingMsgsLimit;
		// matchMsg is re-run from the buffer when a later
		// step is set, claiming the right one then.
		return false, true, types.Step{}
	}
	// CSeq validation — MUST run before any state-mutating
	// side effects so a rejected wrong-CSeq response is fully
	// side-effect-free. The runner's pairing names the method; an
	// unpaired step is not validated.
	if expected := step.ExpectedCSeqMethod; expected != "" {
		actual := cseqMethodFromResponse(msg.response)
		if !strings.EqualFold(actual, expected) {
			// Status code matched but CSeq did not. Preserve
			// the message so a later step (which may expect
			// this CSeq value) can claim it.
			return false, true, types.Step{}
		}
	}
	// Dialog-scoped matching: when the step carries a Dialog
	// name (either an explicit @dialog annotation in Mermaid,
	// or stamped by the runner on inherited-dialog steps and
	// on resolved response steps), require the response's
	// Call-ID to match that named dialog's Call-ID. This
	// distinguishes concurrent @dialog flows on the same
	// endpoint whose responses share status code and CSeq.
	//
	// A step with no Dialog (direct-Diago tests, single-dialog flows)
	// skips the check: originating-dialog routing can switch the active
	// dialog between a request and its response, so the active dialog is
	// no scoping key.
	if !stepDialogAccepts(c, step.Dialog, msgCallID(msg.response)) {
		return false, true, types.Step{}
	}
	// Branch-tag discrimination. When the step carries a
	// @branch label, the response must belong to that branch's
	// early dialog. The discriminator is the response's To-tag
	// (the peer's tag, distinct per fork). Tagless responses
	// (e.g. 100 Trying) cannot be a specific branch; retain.
	if step.Branch != "" {
		toTag := tagOf(msg.response.To())
		if toTag == "" {
			return false, true, types.Step{}
		}
		// Prefer step.Dialog when the runner stamped it (the
		// authoritative scoping name for response steps); fall
		// back to ActiveName for direct integration-test use.
		parent := step.Dialog
		if parent == "" {
			parent = c.dialogs.ActiveName()
		}
		if !c.dialogs.MatchOrBindBranch(parent, step.Branch, toTag) {
			return false, true, types.Step{}
		}
	}
	// RemoteSDP applies only for a role that is not invalid (RFC 3264),
	// decided against respDialog before this response moved its state, and
	// only to an INVITE's 18x or 2xx before RTP arms: once MonitorBackground
	// runs it reads Raddr, so later answers go through the media exchange
	// (media_exchange.go).
	if msg.response.StatusCode > 0 && c.mediaSession() != nil && msg.sdpRole != SDPRoleInvalid {
		body := sdpFromMessage(msg.response.ContentType(), msg.response.Body())
		isInviteResponse := cseqMethodFromResponse(msg.response) == "INVITE" &&
			((msg.response.StatusCode >= 200 && msg.response.StatusCode < 300) ||
				(msg.response.StatusCode > 100 && msg.response.StatusCode < 200))
		preInitRTP := c.media.load().rtp == nil
		// A WebRTC leg applies one answer: a 200 after a 183 with SDP
		// is latched below, not applied, while the handshake runs.
		webrtcStarted := c.webrtc != nil && c.webrtc.isStarted()
		// An 18x previewing the offer to our bodyless INVITE is not an
		// answer; the 2xx's offer applies.
		ds := c.dialogs.Active()
		offerPreview := msg.response.StatusCode < 200 && ds != nil && ds.DelayedOfferOut()
		if isInviteResponse && preInitRTP && len(body) > 0 && !webrtcStarted && !offerPreview {
			// We offered: controlling agent, DTLS server. A 2xx that offers
			// to our bodyless INVITE makes us the answerer: controlled.
			offered := ds == nil || !ds.DelayedOfferOut()
			if err := d.applyRemoteSDP(c, body, true, offered); err != nil {
				log.Printf("diago %q: parse remote SDP from response: %v", d.name, err)
			} else {
				c.mu.Lock()
				c.negotiatedSDP = body
				c.mu.Unlock()
				// An 18x previewing the answer to our offer is early media:
				// RTP flows before the 2xx.
				if msg.response.StatusCode < 200 && c.webrtc == nil {
					d.initRTP(c)
				}
			}
		} else if len(body) > 0 {
			// Capture the body for assertion replay without
			// applying it to the media session.
			c.mu.Lock()
			c.negotiatedSDP = body
			c.mu.Unlock()
		}
	}
	d.captureLastReceived(nil, msg.response)
	return true, false, types.Step{
		StatusCode: msg.response.StatusCode,
		Method:     msg.response.Reason,
		Type:       types.StepTypeResponse,
	}
}

// matchRequest is matchMsg for an inbound request.
func (d *Diago) matchRequest(c *call, msg incomingMsg, step types.Step) (matched bool, stash bool, result types.Step) {
	method := string(msg.request.Method)

	// An inbound INVITE's SDP is handled entirely in blockingHandler
	// now — applied to the media session and latched as negotiated
	// state there. matchMsg only runs for messages a step Expects, so
	// duplicating either action here would both race SetRemoteAddr and
	// re-latch a body the media session may have rejected.

	// Initialize RTP after receiving ACK. An ACK to a rejected INVITE
	// does not: initRTP would read Raddr while the next INVITE's
	// handler writes it.
	if method == "ACK" && !msg.failureAck {
		// A delayed-offer answer rides the ACK: kept as the remote
		// sticky SDP for RemoteNegotiatedSDP. The sender keeps its own
		// through captureLastSent.
		if body := sdpFromMessage(msg.request.ContentType(), msg.request.Body()); len(body) > 0 {
			c.mu.Lock()
			c.negotiatedSDP = body
			c.mu.Unlock()
		}
		d.initRTP(c)
	}

	// Dialog-scoped as responses are: with step.Dialog set, the request's
	// Call-ID must match that dialog's.
	if !stepDialogAccepts(c, step.Dialog, msgCallID(msg.request)) {
		return false, true, types.Step{}
	}

	// Branch-tag discrimination for requests. The
	// discriminator depends on dialog role:
	//   - UAS-receive (we sent 2xx with our LocalTag): the peer
	//     echoes that tag in the request's To header. Branches
	//     differ by To-tag (each branch has a distinct LocalTag).
	//   - UAC-receive (we sent INVITE, peer is the callee): the
	//     peer's tag is in the request's From header; our LocalTag
	//     is in To (shared across all siblings, NOT a
	//     discriminator). Branches differ by From-tag.
	// Default to UAS-side (To-tag) when role is unknown — the cert
	// primary use case is sipmaid-as-forking-proxy receiving ACK.
	methodMatches := (step.Type == types.StepTypeSend && method == step.Method) ||
		(step.Method != "" && step.StatusCode == 0 && method == step.Method)
	if methodMatches && step.Branch != "" {
		parent := step.Dialog
		if parent == "" {
			parent = c.dialogs.ActiveName()
		}
		parentState := c.dialogs.Get(parent)
		msgTag := tagOf(msg.request.To())
		if parentState != nil && parentState.CurrentRole() == dialog.RoleUAC {
			msgTag = tagOf(msg.request.From())
		}
		if msgTag == "" {
			return false, true, types.Step{}
		}
		if !c.dialogs.MatchOrBindBranch(parent, step.Branch, msgTag) {
			return false, true, types.Step{}
		}
	}

	if methodMatches {
		d.captureLastReceived(msg.request, nil)
		return true, false, types.Step{
			Method: method,
			Type:   types.StepTypeSend,
		}
	}

	// A valid in-dialog request that does not match the CURRENT step is
	// RETAINED, not dropped, so a later step can claim it. Without this, a
	// BYE arriving back-to-back with (and ahead of) an expected ACK is
	// discarded while Expect waits for the ACK, and the later Expect(BYE)
	// times out. Mirrors the response-side out-of-order stash.
	return false, true, types.Step{}
}

// cseqMethodFromResponse extracts the method portion of the CSeq
// header per RFC 3261 §20.16. Returns "" if absent or malformed.
func cseqMethodFromResponse(resp *sip.Response) string {
	if resp == nil || resp.CSeq() == nil {
		return ""
	}
	return assertpkg.CSeqMethod(resp.CSeq().Value())
}

// stepDialogAccepts reports whether a message with callID may match a step
// scoped to dialogName: false only when that dialog is known, has a Call-ID
// and it differs from the message's. A step without a dialog, an unknown
// dialog, one without a Call-ID yet, or a message without one all pass, so
// a scenario is scoped only where it asks to be. Without it, concurrent
// consultative-transfer legs on one endpoint would race over which inbound
// REFER, NOTIFY or INVITE-with-Replaces claims which pending Expect.
func stepDialogAccepts(c *call, dialogName, callID string) bool {
	if dialogName == "" || callID == "" || c.dialogs == nil {
		return true
	}
	ds := c.dialogs.Get(dialogName)
	if ds == nil || ds.Identity().CallID == "" {
		return true
	}
	return ds.Identity().CallID == callID
}

// stashMessage retains an inbound message that matched in shape but was
// rejected by matchMsg (CSeq, dialog, or branch mismatch). A later step
// re-runs matchMsg over the buffer and may claim it. Bounded by
// pendingMsgsLimit; oldest entry is dropped on overflow.
func (d *Diago) stashMessage(c *call, msg incomingMsg) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pendingMsgs) >= pendingMsgsLimit {
		log.Printf("diago %q: pending-msgs buffer full (cap %d); dropping oldest entry", d.name, pendingMsgsLimit)
		c.pendingMsgs = c.pendingMsgs[1:]
	}
	c.pendingMsgs = append(c.pendingMsgs, msg)
}

// claimFromStash walks the retention buffer for a message satisfying
// step. Returns the matched message + the result step plus ok=true on
// hit. On hit, the entry is removed.
func (d *Diago) claimFromStash(c *call, step types.Step) (incomingMsg, types.Step, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, msg := range c.pendingMsgs {
		matched, _, result := d.matchMsgLocked(c, msg, step)
		if matched {
			c.pendingMsgs = append(c.pendingMsgs[:i], c.pendingMsgs[i+1:]...)
			return msg, result, true
		}
	}
	return incomingMsg{}, types.Step{}, false
}

// matchMsgLocked invokes matchMsg from within a c.mu-held context.
// matchMsg itself acquires c.mu internally on a successful match
// (SDP / negotiated-SDP updates), so we MUST release the lock around
// the call and re-acquire afterward. Between unlock and re-lock, the
// stash slice could be mutated concurrently. This is safe for
// concurrent Expect on DIFFERENT calls (each owns its own c.mu and
// stash); it relies on a single call being driven by one runner
// goroutine, so no two Expects race the same call's stash.
func (d *Diago) matchMsgLocked(c *call, msg incomingMsg, step types.Step) (bool, bool, types.Step) {
	c.mu.Unlock()
	defer c.mu.Lock()
	return d.matchMsg(c, msg, step)
}

// ownsCallID reports whether one of the call's dialogs carries callID, fork
// branches and promoted fork roots included. Every dialog has one: minted for
// a request it sends, the INVITE's for one it receives.
func ownsCallID(dialogs *dialog.Manager, callID string) bool {
	_, ok := dialogs.ByMessage(callID, "", "")
	return ok
}

// rejectForeign answers an in-dialog request for another call 481 (RFC 3261
// §12.2.2), such as a BYE from a call a previous scenario left on a shared
// port. It is logged Auto, so the audit skips it, and no step sees it.
func (d *Diago) rejectForeign(c *call, req *sip.Request, tx sip.ServerTransaction) {
	d.captureSIPMessage(captureDirectionInbound, req)
	res := sip.NewResponseFromRequest(req, sip.StatusCallTransactionDoesNotExists, "Call/Transaction Does Not Exist", nil)
	if err := respondTx(tx, req, res); err != nil {
		log.Printf("diago %q: 481 to %s for Call-ID %q: %v", d.name, req.Method, msgCallID(req), err)
	}
	in, out := d.inboundLog(req), outboundLog(res)
	in.Auto, out.Auto = true, true
	c.mu.Lock()
	c.logMessage(in)
	c.logMessage(out)
	c.mu.Unlock()
	d.captureSIPMessage(captureDirectionOutbound, res)
}
