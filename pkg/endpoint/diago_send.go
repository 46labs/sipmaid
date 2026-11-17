package endpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"log"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/sipmime"
	"github.com/46labs/sipmaid/pkg/types"
)

// inviteFinalKey is the Call-ID + CSeq number pair an ACK repeats.
type inviteFinalKey struct {
	callID string
	cseq   uint32
}

// inviteGate opens once sipgo's INVITE client transaction has passed its
// first final up (status set) or ended without one (err set). sipgo writes
// its automatic ACK to a non-2xx before the pass-up, and on WS/WSS that
// write is two unlocked socket writes, so no other frame may go out until
// the gate opens.
type inviteGate struct {
	done     chan struct{}
	status   int
	err      error
	observed bool // the response path forwarded a non-2xx final; under inviteFinalsMu
	// invite is the request sipgo's transaction sent, final its first final:
	// what sipgo's ACK to a non-2xx is built from.
	invite *sip.Request
	final  *sip.Response
}

// retransmitHooks are test seams, nil in production.
var retransmitHooks struct {
	beforeWrite func() // on the retransmit goroutine, before each copy
	enterAwait  func() // in awaitRetransmits, before it waits
}

// inviteGateHooks are test seams, nil in production.
var inviteGateHooks struct {
	beforeRelease func() // on the drain goroutine, before the gate opens
	enterWait     func() // on a step, once it is blocked on a gate
}

func (g *inviteGate) isOpen() bool {
	select {
	case <-g.done:
		return true
	default:
		return false
	}
}

func (g *inviteGate) wait(ctx context.Context) error {
	if g.isOpen() {
		return nil
	}
	if inviteGateHooks.enterWait != nil {
		inviteGateHooks.enterWait()
	}
	select {
	case <-g.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// awaitObservedFinals blocks a write on a WS/WSS endpoint until every
// observed gate is open, re-scanning because another call's final can land
// meanwhile. Unobserved finals never block: a CANCEL must go out during a
// pending INVITE.
func (d *Diago) awaitObservedFinals(ctx context.Context) error {
	if !d.isWebSocket() {
		return nil
	}
	for {
		gate := d.observedPendingGate()
		if gate == nil {
			return nil
		}
		if err := gate.wait(ctx); err != nil {
			return fmt.Errorf("diago %q: waiting for sipgo's ACK to a rejected INVITE: %w", d.name, err)
		}
	}
}

func (d *Diago) observedPendingGate() *inviteGate {
	d.inviteFinalsMu.Lock()
	defer d.inviteFinalsMu.Unlock()
	for _, gates := range d.inviteFinals {
		for _, g := range gates {
			if g.observed && !g.isOpen() {
				return g
			}
		}
	}
	return nil
}

// dropGate removes the gate under key, only if it is g when g is not nil.
// The caller holds inviteFinalsMu.
func (d *Diago) dropGate(key inviteFinalKey, g *inviteGate) *inviteGate {
	gates := d.inviteFinals[key.callID]
	gate := gates[key.cseq]
	if gate == nil || g != nil && gate != g {
		return nil
	}
	delete(gates, key.cseq)
	if len(gates) == 0 {
		delete(d.inviteFinals, key.callID)
	}
	return gate
}

// takeInviteGate removes the gate for key and waits for it to open. nil
// means no INVITE was sent under that key.
func (d *Diago) takeInviteGate(ctx context.Context, key inviteFinalKey) (*inviteGate, error) {
	d.inviteFinalsMu.Lock()
	gate := d.dropGate(key, nil)
	d.inviteFinalsMu.Unlock()
	if gate == nil {
		return nil, nil
	}
	if err := gate.wait(ctx); err != nil {
		return nil, fmt.Errorf("diago %q: waiting for the final to INVITE cseq %d: %w", d.name, key.cseq, err)
	}
	if gate.err != nil {
		return nil, fmt.Errorf("diago %q: ACK for INVITE cseq %d: %w", d.name, key.cseq, gate.err)
	}
	return gate, nil
}

// sendRequest constructs and sends a SIP request.
func (d *Diago) sendRequestOn(ctx context.Context, c *call, step types.Step) error {
	method := sip.RequestMethod(step.Method)

	// Retransmission is UDP only (RFC 3261 §17.1.1.2). Validation checks
	// this too; a setup-resolved transport is only known here.
	if step.Retransmit > 0 && d.transport() != types.TransportUDP {
		return fmt.Errorf("diago %q: @retransmit needs transport=udp, have %s", d.name, d.cfg.Transport)
	}

	// CANCEL takes a dedicated path: per RFC 3261 §9.1 it MUST mirror the
	// INVITE's Recipient, top Via (same branch), From (with tag), To
	// (without tag), Call-ID, and CSeq number. Constructing it via the
	// generic request path generates a new From-tag and branch, which
	// causes the proxy's transaction layer to fail t_check_trans() and
	// silently drop the CANCEL. Intercept here and build from the saved
	// INVITE *sip.Request indexed by the originating dialog.
	if method == sip.CANCEL {
		return d.sendCancelOn(ctx, c)
	}

	op := &sendOp{d: d, c: c, step: step, method: method, endOffer: func() {}}
	if err := op.buildRequest(); err != nil {
		return err
	}
	defer op.cleanup()
	if err := op.attachOffer(); err != nil {
		return err
	}
	if err := op.finishRequest(); err != nil {
		return err
	}

	// Capture sent headers and body for assertion evaluation. An ACK is
	// captured below, once the gate says which ACK went out.
	if method != sip.ACK {
		d.captureLastSent(c, op.req, nil)
	}

	// The request's own transport decides: a Route or Request-URI with
	// transport=tcp sends this over TCP whatever the participant says.
	if step.Retransmit > 0 && !strings.EqualFold(op.req.Transport(), types.TransportUDP) {
		return fmt.Errorf("diago %q: @retransmit needs a UDP request, this %s goes over %s", d.name, method, op.req.Transport())
	}

	if err := d.awaitObservedFinals(ctx); err != nil {
		return err
	}
	if method == sip.ACK {
		return op.sendACK(ctx)
	}
	if err := op.startTransaction(ctx); err != nil {
		return err
	}
	op.openGate()
	go op.drainResponses()

	// Resolve the fork-group parent ALIAS from originDialog. After a
	// prior Promote, originDialog.Name can be the promoted branch's
	// key ("alias#tag") rather than the alias itself; using that as
	// the parent would scope the new fork group under the branch key
	// and silently leave the alias's routing state stale. Same bug
	// class as the inbound ResetForkGroup site.
	op.parentName = forkParentName(op.ds)
	// Closed once the @retransmit copies are written; the drain stays up
	// until then so a response to a late copy still reaches the steps.
	if step.Retransmit > 0 {
		op.copiesDone = make(chan struct{})
	}
	go op.drainObserver(ctx)

	if step.Retransmit > 0 {
		// In the background, so the step does not wait count x delay;
		// AwaitRetransmits collects it, and the scenario context bounds it.
		d.copyWriters.Add(1)
		c.retransmits.Go(func() {
			defer d.copyWriters.Done()
			defer close(op.copiesDone)
			if err := d.retransmit(ctx, c, step, op.req); err != nil {
				c.mu.Lock()
				if c.retransmitErr == nil {
					c.retransmitErr = err
				}
				c.mu.Unlock()
			}
		})
	}
	return nil
}

// sendOp is one sendRequestOn in flight: the request under construction and
// the state its goroutines and deferred cleanup share.
type sendOp struct {
	d      *Diago
	c      *call
	step   types.Step
	method sip.RequestMethod

	// ds is the dialog the request was built on, captured before the send:
	// the response goroutine fires FSM events on it even if SetDialog
	// switches the active dialog before a response arrives.
	ds       *dialog.State
	id       dialog.IdentitySnapshot
	inDialog bool
	req      *sip.Request
	cseq     uint32
	// fromUser and toUser are the users on the wire, which STIR signs.
	fromUser, toUser string

	role         SDPRole
	generatedSDP []byte
	ackFromFork  bool
	// offerOnFork marks a re-INVITE offer, or an initial INVITE's on a
	// call with RTP armed, built on a fork of the media session
	// (buildForkOffer); it is dropped unless the transaction starts.
	offerOnFork bool
	// newDialogMedia marks a new dialog's INVITE on a call with RTP armed:
	// a 2xx offer to it, when it went bodyless, opens an exchange as a
	// re-INVITE's does.
	newDialogMedia bool
	// endOffer ends the hold on auto-answered refreshes, once (refresh.go).
	endOffer  func()
	txStarted bool

	tx       sip.ClientTransaction
	gate     *inviteGate
	gateKey  inviteFinalKey
	branchID string
	respChan chan *sip.Response
	// parentName is the fork-group parent alias (forkParentName).
	parentName string
	// copiesDone is closed once the @retransmit copies are written.
	copiesDone chan struct{}
	// seed and seen spot a byte-identical response, a retransmission; only
	// drainObserver's goroutine touches them.
	seed maphash.Seed
	seen map[uint64]bool
}

// buildRequest builds the request's start line and headers from the step
// and the active dialog, and registers the call under its Call-ID.
func (op *sendOp) buildRequest() error {
	// The address we advertise to the peer. Equals the bind address unless
	// the participant set advertise_sip (1:1 NAT).
	localHost, localPort := op.d.advHost, op.d.advPort

	// Determine SIP users for From/To/R-URI. Step headers can override:
	//   @header From-User: +15551234567
	//   @header To-User: +18005551234
	// From-Host and From-Display (below) override the rest of the From.
	fromUser := strings.ToLower(op.d.name)
	toUser := strings.ToLower(op.step.To)
	if v, ok := op.step.Headers["From-User"]; ok {
		fromUser = v
	}
	if v, ok := op.step.Headers["To-User"]; ok {
		toUser = v
	}

	// In-dialog requests (BYE, re-INVITE after dialog established) use
	// dialog state: same Call-ID, From-tag, To-tag, Route set. A second
	// INVITE on an established dialog is a re-INVITE — RFC 3261 §14 — and
	// must carry the dialog's To-tag, RouteSet, and remote-target R-URI.
	//
	// Snapshot the dialog's identity once under State.identityMu so the
	// request build sees a coherent set of fields even if the response
	// goroutine writes through CaptureFromResponse concurrently.
	ds := op.c.dialogs.Active()
	id := ds.Identity()
	// In-dialog once established (the 2xx) or once a tagged 1xx made an
	// early dialog (RFC 3261 §12.2): an early PRACK, UPDATE or re-INVITE
	// built out of dialog carries no To-tag or Route, and peers reject it.
	inDialog := id.Established || ds.IsEarlyDialog()

	// RFC 3311 §5.1: UPDATE only after the first 1xx or in an established
	// dialog. An earlier one is an error, not an illegal message on the wire.
	if op.method == sip.UPDATE {
		if !ds.HasFirstProvisional() && !phaseAtLeastAnswered(ds.CurrentPhase()) {
			// AllowIllegal sends it anyway, for a negative test that
			// asserts the peer's 481; the violation is logged.
			if op.step.AllowIllegal {
				ds.LogEvent(dialog.EventUpdateRejected)
			} else {
				return fmt.Errorf("diago %q: UPDATE in phase %q without prior 1xx — RFC 3311 §5.1 prohibits UPDATE before the first provisional response (set @allow_illegal on the step to override for negative tests)", op.d.name, ds.CurrentPhase())
			}
		}
	}

	// Capture the peer participant name on the first INVITE so the
	// runner cleanup can construct a routable BYE without re-parsing
	// dialog identity from headers.
	if op.method == sip.INVITE && !inDialog && id.PeerName == "" && op.step.To != "" {
		ds.SetPeerName(op.step.To)
	}

	// Out-of-dialog INVITE: clear any prior fork-group routing state on
	// this dialog name before a new fork group forms (receive side binds
	// branches as forked responses arrive). Idempotent no-op when none.
	if op.method == sip.INVITE && !inDialog {
		op.c.dialogs.ResetForkGroup(op.c.dialogs.ActiveName())
		op.c.dropForkSeed(ds)
	}
	// Every new INVITE opens a fresh O/A cycle, so a 2xx or 18x without an
	// offer can again be a delayed-offer answer. A re-INVITE sent while
	// another INVITE transaction is open (RFC 3261 §14.1 forbids it;
	// scenarios send it to test the peer's 500/491) opens none: the latches
	// still describe the open INVITE, whose ACK needs them.
	if op.method == sip.INVITE && (!inDialog || ds.CurrentPhase() != dialog.PhaseUpdating) {
		ds.SetInviteOACompleted(false)
		// Same transaction lifetime: the latch describes the INVITE
		// opening here, so an early-offer re-INVITE later on the same
		// dialog does not inherit a delayed-offer ACK.
		ds.SetDelayedOfferOut(op.step.SDP.DelayedSDP())
	}

	// Resolve the target address. For in-dialog requests with a captured
	// remote Contact (RemoteURI), prefer that as the wire target — the
	// peer's Contact is the authoritative dialog target per RFC 3261
	// §12.2.1. Participant-name resolution can legitimately be empty on
	// the UAS side where the test harness only configured the inbound
	// route (e.g., UAS has no resolver entry for the UAC name), so a
	// hard-fail on resolveTarget would block correct UAS-initiated
	// in-dialog requests.
	var recipientURI sip.Uri
	var targetAddr string
	if inDialog && id.RemoteURI != "" {
		var parsed sip.Uri
		if err := sip.ParseUri(id.RemoteURI, &parsed); err == nil {
			recipientURI = parsed
			port := parsed.Port
			if port == 0 {
				port = 5060
			}
			targetAddr = net.JoinHostPort(parsed.Host, strconv.Itoa(port))
		}
	}
	if targetAddr == "" {
		targetAddr = op.d.resolveTarget(op.step.To)
	}
	if targetAddr == "" {
		return fmt.Errorf("diago %q: cannot resolve target %q", op.d.name, op.step.To)
	}

	targetHost, targetPortStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		targetHost = targetAddr
		targetPortStr = "5060"
	}
	targetPort, _ := strconv.Atoi(targetPortStr)

	// Hosts on the wire. A participant with a domain addresses its
	// out-of-dialog requests to that domain, as a registering softphone
	// does: R-URI, To and From carry the domain and the wire destination
	// stays the target (RFC 3261 §8.1.1.1 and §10.2). REGISTER also puts
	// no user in the R-URI and the credential user in From and To.
	fromHost, fromPort := localHost, localPort
	toHost, toPort := targetHost, targetPort
	var destination string
	if !inDialog && op.d.cfg.Domain != "" {
		fromHost, fromPort = op.d.cfg.Domain, 0
		toHost, toPort = op.d.cfg.Domain, 0
		destination = targetAddr
	}
	if op.method == sip.REGISTER {
		user := op.d.authUser()
		if _, ok := op.step.Headers["From-User"]; !ok {
			fromUser = user
		}
		if _, ok := op.step.Headers["To-User"]; !ok {
			toUser = user
		}
		if op.d.cfg.Domain == "" {
			fromHost, fromPort = localHost, 0
			toHost, toPort = localHost, 0
		}
		recipientURI = sip.Uri{Scheme: "sip", Host: toHost}
		destination = targetAddr
	}

	// From-Host / From-Display override the From only; R-URI and To still
	// address the target. A dialog's From is fixed by its creating request
	// (RFC 3261 §12.2.1.1), so a recorded one wins over step overrides.
	fromDisplay := op.d.name
	sticky := inDialog && id.LocalFrom.Recorded()
	if v, ok := op.step.Headers["From-Host"]; ok && !sticky {
		h, p, err := types.SplitAdvertiseSIP(v, 0)
		if err != nil {
			return fmt.Errorf("diago %q: From-Host %q: %w", op.d.name, v, err)
		}
		fromHost, fromPort = h, p
	}
	if v, ok := op.step.Headers["From-Display"]; ok && !sticky {
		q, err := types.QuoteDisplayName(v)
		if err != nil {
			return fmt.Errorf("diago %q: From-Display %q: %w", op.d.name, v, err)
		}
		fromDisplay = q
	}
	fromURI := sip.Uri{Scheme: "sip", User: fromUser, Host: fromHost, Port: fromPort}
	if sticky {
		var err error
		if fromURI, err = partyURI(id.LocalFrom); err != nil {
			return fmt.Errorf("diago %q: dialog From %q: %w", op.d.name, id.LocalFrom.URI, err)
		}
		// STIR signs the origin on the wire.
		fromDisplay, fromUser = id.LocalFrom.Display, fromURI.User
	}

	// R-URI: out-of-dialog uses toUser + resolved target; in-dialog
	// recipientURI is already set from RemoteURI above.
	if recipientURI.Host == "" {
		recipientURI = sip.Uri{
			Scheme: "sip",
			User:   toUser,
			Host:   toHost,
			Port:   toPort,
		}
	}

	req := sip.NewRequest(op.method, recipientURI)
	if destination != "" {
		req.SetDestination(destination)
	}

	// From header — reuse tag for in-dialog.
	fromParams := sip.NewParams()
	if inDialog && id.LocalTag != "" {
		fromParams.Add("tag", id.LocalTag)
	} else {
		tag := sip.GenerateTagN(16)
		fromParams.Add("tag", tag)
		ds.SetLocalTag(tag)
	}
	if op.method == sip.INVITE && !inDialog {
		ds.SetLocalFrom(dialog.FromIdentity{Display: fromDisplay, URI: fromURI.String()})
	}
	req.AppendHeader(&sip.FromHeader{
		DisplayName: fromDisplay,
		Address:     fromURI,
		Params:      fromParams,
	})

	// To header — include To-tag for in-dialog.
	toParams := sip.NewParams()
	if inDialog && id.RemoteTag != "" {
		toParams.Add("tag", id.RemoteTag)
	}
	// In-dialog, To is the dialog's remote URI (RFC 3261 §12.2.1.1).
	toDisplay, toURI := op.step.To, sip.Uri{Scheme: "sip", User: toUser, Host: toHost, Port: toPort}
	if inDialog && id.RemoteParty.Recorded() {
		var err error
		if toURI, err = partyURI(id.RemoteParty); err != nil {
			return fmt.Errorf("diago %q: dialog To %q: %w", op.d.name, id.RemoteParty.URI, err)
		}
		// STIR signs the destination on the wire.
		toDisplay, toUser = id.RemoteParty.Display, toURI.User
	}
	if op.method == sip.INVITE && !inDialog {
		ds.SetRemoteParty(dialog.FromIdentity{Display: toDisplay, URI: toURI.String()})
	}
	req.AppendHeader(&sip.ToHeader{
		DisplayName: toDisplay,
		Address:     toURI,
		Params:      toParams,
	})

	// Route headers from Record-Route (in-dialog only).
	if inDialog {
		for _, rs := range id.RouteSet {
			var parsed sip.Uri
			if err := sip.ParseUri(rs, &parsed); err == nil {
				req.AppendHeader(&sip.RouteHeader{Address: parsed})
			}
		}
	}

	req.AppendHeader(op.d.contact())

	callID := sip.CallIDHeader(id.CallID)
	req.AppendHeader(&callID)

	// Register this call under its Call-ID before sending, so the response
	// goroutine (and any inbound in-dialog request) resolves back to c rather
	// than falling through to currentCall. Client-created calls are registered
	// at send; idempotent for the 1:1 path.
	op.d.registerCall(id.CallID, op.c)

	// CSeq — ACK reuses the CSeq of the INVITE it acknowledges (RFC 3261 17.1.1.3).
	var cseqVal uint32
	if op.method == sip.ACK {
		op.c.mu.Lock()
		cseqVal = op.c.takeAckTarget(id.CallID, id.LastInviteCSeq)
		op.c.mu.Unlock()
	} else {
		cseqVal = op.d.nextCSeqOn(op.c)
		if op.method == sip.INVITE {
			ds.SetLastInviteCSeq(cseqVal)
		}
	}
	req.AppendHeader(&sip.CSeqHeader{
		SeqNo:      cseqVal,
		MethodName: op.method,
	})

	maxfwd := sip.MaxForwardsHeader(70)
	req.AppendHeader(&maxfwd)

	cl := sip.ContentLengthHeader(0)
	req.AppendHeader(&cl)

	viaParams := sip.NewParams()
	viaParams.Add("branch", sip.GenerateBranch())
	req.AppendHeader(&sip.ViaHeader{
		ProtocolName:    "SIP",
		ProtocolVersion: "2.0",
		Transport:       strings.ToUpper(op.d.transport()),
		Host:            localHost,
		Port:            localPort,
		Params:          viaParams,
	})

	op.ds, op.id, op.inDialog, op.req, op.cseq = ds, id, inDialog, req, cseqVal
	op.fromUser, op.toUser = fromUser, toUser
	return nil
}

// attachOffer classifies the SDP role of the request and attaches the
// generated description when the role and the step call for one.
func (op *sendOp) attachOffer() error {
	// The SDP role says what a body means; attaching decides whether one
	// goes out. An INVITE attaches LocalSDP as offer or answer. A PRACK or
	// UPDATE never does (RFC 3262 §3 and RFC 3311 §5 allow them bodyless):
	// a scenario's own body makes it an offer. The O/A transition runs after
	// applyStepPayload, below, so it sees that body.
	var err error
	// An in-dialog request that can carry an offer holds off auto-answered
	// refreshes from before its offer state is read until its final
	// response (refresh.go); cleanup ends a hold whose transaction never started.
	if op.inDialog && (op.method == sip.INVITE || op.method == sip.UPDATE || op.method == sip.PRACK) {
		op.endOffer = op.c.outboundOffer()
	}
	if op.ds != nil && (op.method == sip.INVITE || op.method == sip.PRACK || op.method == sip.UPDATE || op.method == sip.ACK) {
		op.role = SDPRoleFor(DirectionOutbound, string(op.method), 0, op.ds.OfferState(), op.ds.InviteOACompleted())
		parts := bodyParts(op.step)
		// PRACK/UPDATE never auto-attach, but a `generated` part is an
		// explicit opt-in to the same SDP, so produce it whenever the
		// step asks for one.
		wantSDP := AutoAttachLocalSDP(string(op.method), op.role) ||
			(hasGeneratedPart(parts) && (op.role == SDPRoleOffer || op.role == SDPRoleAnswer))
		// The ACK answer additionally requires the delayed-offer latch.
		// SDPRoleAnswer on an outbound ACK is reachable without any
		// delayed offer — an INVITE whose body holds other than exactly
		// one SDP part leaves OfferNone (sipmime.SDPFromBody yields
		// nothing), and the peer's 2xx then moves the dialog to
		// OfferRemote. Those calls must keep the bodyless ACK they send
		// today, so role alone is not a sufficient gate.
		// Nor without the 2xx's offer: OfferRemote may be a later UPDATE's.
		if op.method == sip.ACK && (!op.ds.DelayedOfferOut() || !op.ds.OfferIn2xx(op.cseq)) {
			wantSDP = false
		}
		// `@sdp.mode delayed` suppresses SDP GENERATION only (RFC 3261
		// §13.2.1). An explicit body from applyStepPayload below still
		// lands, and the OfferState transition keys on the SDP actually
		// on the wire, so a suppressed description leaves the dialog in
		// OfferNone and the delayed-offer rows of the role table take
		// over on the next message.
		if op.step.SDP.SuppressSDP() {
			wantSDP = false
		}
		op.newDialogMedia = op.method == sip.INVITE && !op.inDialog && op.c.media.load().rtp != nil
		if op.c.mediaSession() != nil && wantSDP {
			switch {
			case op.method == sip.INVITE && (op.inDialog || op.c.media.load().rtp != nil) && op.role == SDPRoleOffer:
				// A re-INVITE's offer may open an exchange, as may a new
				// dialog's on a call with media: its answer moves the
				// call's one stream. Any return before the transaction
				// exists drops it (cleanup).
				op.generatedSDP, _, err = op.d.buildForkOffer(op.c, op.step, op.ds, op.cseq, dialog.RoleUAC, !op.inDialog)
				op.offerOnFork = true
			case op.method == sip.ACK && op.role == SDPRoleAnswer:
				// A bodyless re-INVITE's 2xx offer is answered from its
				// exchange, which commits once the ACK is written.
				op.generatedSDP, op.ackFromFork, err = op.d.buildLocalSDPFor(op.c, op.step, op.role, op.ds, op.ds, op.cseq, dialog.RoleUAC)
			default:
				op.generatedSDP, err = op.d.buildLocalSDP(op.c, op.step, op.role, op.ds)
			}
			if err != nil {
				return err
			}
			if generatedSent(op.step) {
				op.generatedSDP = op.c.stampSent(op.ds, op.method == sip.INVITE && !op.inDialog, op.generatedSDP)
			}
			// A multipart step routes this SDP into its generated
			// part instead; attaching it here would be overwritten.
			if len(parts) == 0 {
				op.req.SetBody(op.generatedSDP)
				op.req.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
			}
		} else if op.role == SDPRoleInvalid {
			log.Printf("diago %q: outbound %s in OfferState=%s — RFC 3264 forbids new SDP in this state (warn-only)",
				op.d.name, op.method, op.ds.OfferState())
		}
	}
	return nil
}

// cleanup runs when sendRequestOn returns. A re-INVITE offer on a fork is
// dropped unless its transaction started, as is the hold on auto-answered
// refreshes; an ACK's exchange is settled by then (committed once written
// with the fork's answer, otherwise dropped).
func (op *sendOp) cleanup() {
	if op.offerOnFork && !op.txStarted {
		op.d.dropExchange(op.c, op.ds, op.cseq, dialog.RoleUAC)
	}
	if !op.txStarted {
		op.endOffer()
	}
	if op.method == sip.ACK && op.ds != nil {
		op.d.dropExchange(op.c, op.ds, op.cseq, dialog.RoleUAC)
	}
}

// finishRequest adds the RAck, capability and step headers, the step body
// and credentials, moves the offer state, signs an INVITE and applies the
// host override.
func (op *sendOp) finishRequest() error {
	// RAck (RFC 3262 §7.2: rseq cseq method) from the last reliable 1xx
	// received; without one the PRACK goes out bare, and the peer's 481 is
	// the scenario's to assert. A step's own RAck replaces it, for a test
	// of the peer's mismatch handling.
	ownRAck := slices.ContainsFunc(slices.Collect(maps.Keys(op.step.Headers)), func(n string) bool { return strings.EqualFold(n, "RAck") })
	if op.method == sip.PRACK && op.ds != nil && !ownRAck {
		rseq, cseq, prevMethod := op.ds.LastReceivedRSeq()
		if rseq != 0 && prevMethod != "" {
			// The method verbatim: RFC 3262's ABNF makes an
			// extension method case-sensitive.
			rack := fmt.Sprintf("%d %d %s", rseq, cseq, prevMethod)
			op.req.AppendHeader(sip.NewHeader("RAck", rack))
		}
	}

	// An INVITE advertises Allow (RFC 3261 §20.5) and Supported option tags
	// (§20.37, such as "replaces"), per participant.
	if op.method == sip.INVITE {
		op.d.capabilityHeaders(op.req)
	}

	// Apply custom headers and structured body.
	if err := applyStepPayload(op.step, op.generatedSDP, op.req); err != nil {
		return fmt.Errorf("diago %q: apply payload: %w", op.d.name, err)
	}
	// A PRACK or UPDATE without SDP opens no offer; a bodyless re-INVITE
	// still does (its 2xx carries one).
	if op.method != sip.INVITE && len(sdpFromMessage(op.req.ContentType(), op.req.Body())) == 0 {
		op.endOffer()
	}

	// Answer a pending 401/407 for this method, unless the step carries
	// the header itself.
	if err := op.d.applyCredentials(op.ds, op.step, op.req); err != nil {
		return fmt.Errorf("diago %q: digest credentials: %w", op.d.name, err)
	}

	// After applyStepPayload, so a scenario's own PRACK or UPDATE body
	// counts. Only SDP moves O/A state: a bodyless message, or a multipart
	// body without SDP (PIDF-LO alone), sent no offer. An ACK's SDP answers
	// only its 2xx's offer, never a later UPDATE's.
	if op.ds != nil && (op.method == sip.INVITE || op.method == sip.PRACK || op.method == sip.UPDATE || op.method == sip.ACK) &&
		(op.role == SDPRoleOffer || op.role == SDPRoleAnswer) &&
		(op.method != sip.ACK || op.ds.OfferIn2xx(op.cseq)) &&
		len(sipmime.SDPFromBody(contentTypeValue(op.req.ContentType()), op.req.Body())) > 0 {
		// ACK is deliberately excluded from the snapshot: the snapshot
		// exists so a 4xx-6xx final can roll OfferState back, keyed on
		// (cseq, method). An ACK draws no response, so a snapshot taken
		// here would stay valid indefinitely and could later be applied
		// to an unrelated transaction that reuses the number.
		if op.method != sip.ACK {
			op.ds.SnapshotOfferForTransaction(cseqNo(op.req), string(op.method))
		}
		op.ds.SetOfferState(nextOfferStateAfter(op.ds.OfferState(), op.role, DirectionOutbound))
		if op.role == SDPRoleAnswer {
			op.ds.SetInviteOACompleted(true)
		}
	}

	// STIR/SHAKEN: sign INVITE with an Identity header if configured.
	if op.method == sip.INVITE && op.d.stirSignKey != nil {
		// The first P-Asserted-Identity TN, else From (ATIS-1000074 §5.2.2).
		orig := e164(op.fromUser)
		if asserted := assertedTNs(op.req); len(asserted) > 0 {
			orig = asserted[0]
		}
		identity, err := op.d.signIdentityHeader(orig, []string{e164(op.toUser)})
		if err != nil {
			return fmt.Errorf("diago %q: STIR sign: %w", op.d.name, err)
		}
		op.req.AppendHeader(sip.NewHeader("Identity", identity))
	}

	// Override destination for hostnames that won't resolve locally (e.g.,
	// Contact/Record-Route hostnames from the DUT in local dev).
	op.d.applyHostOverride(op.req)
	return nil
}

// sendACK handles the ACK: a 2xx is ACKed here via WriteRequest; a non-2xx was
// ACKed by sipgo's INVITE transaction (RFC 3261 17.1.1.3). The gate's
// status decides; without a gate the dialog state is the only signal.
func (op *sendOp) sendACK(ctx context.Context) error {
	op.c.mu.Lock()
	op.c.logMessage(outboundLog(op.req))
	op.c.mu.Unlock()
	gate, gateErr := op.d.takeInviteGate(ctx, inviteFinalKey{callID: op.id.CallID, cseq: op.cseq})
	if gateErr != nil {
		return gateErr
	}
	acked := gate != nil && gate.status >= 300
	wire := op.req
	if acked {
		// sipgo's transaction sent this ACK, not the one built here.
		wire = failureAck(gate.invite, gate.final)
	}
	op.d.captureLastSent(op.c, wire, nil)
	op.d.captureSIPMessage(captureDirectionOutbound, wire)
	// An ACK leaving this INVITE's 2xx offer unanswered (owed: not a
	// later UPDATE's). Suppressed by the step, it arms no RTP: this side
	// never agreed to the offer.
	owed := !acked && op.ds.TakeOfferIn2xx(op.cseq)
	unanswered := owed && op.ds.DelayedOfferOut() && op.ds.OfferState() == dialog.OfferRemote &&
		len(sdpFromMessage(op.req.ContentType(), op.req.Body())) == 0
	armRTP := !unanswered || !op.step.SDP.SuppressSDP()
	// Re-snapshot Established — captureDialogState may have run
	// since the top-of-function snapshot if a 2xx arrived during
	// the build phase. Cheap RLock; the read is single-field.
	if acked || (gate == nil && !op.ds.Identity().Established) {
		// No FSM transition fires here — the dialog is on the
		// terminate-on-error path, not the answer-completion
		// path.
		op.d.initRTP(op.c)
		return nil
	}
	op.d.pinTransport(op.req)
	err := op.d.client.WriteRequest(op.req)
	if err == nil {
		if op.ackFromFork && sameAudio(op.generatedSDP, sdpFromMessage(op.req.ContentType(), op.req.Body())) {
			op.d.commitAnswerSent(op.c, op.ds, op.cseq, dialog.RoleUAC)
		}
		if op.generatedSDP != nil && sameAudio(op.generatedSDP, sdpFromMessage(op.req.ContentType(), op.req.Body())) {
			op.d.noteWish(op.c, op.ds, op.step, false)
		}
		if unanswered {
			op.ds.LogEvent(dialog.EventOfferUnanswered)
			// A re-INVITE's unanswered offer leaves the session as it
			// was (RFC 3261 §14.1), and the next INVITE may offer.
			// An initial INVITE has no session to fall back to.
			if op.c.media.load().rtp != nil {
				op.ds.SetOfferState(dialog.OfferNone)
			}
		}
		if armRTP {
			op.d.initRTP(op.c)
		}
		// Only from PhaseAnswering: a re-ACK, or an ACK after the
		// dialog moved on, changes nothing.
		if op.ds.CurrentPhase() == dialog.PhaseAnswering {
			transitionOn(op.ds, dialog.EventAckSent)
		}
	}
	return err
}

// startTransaction logs and captures the request, registers the response
// observer for its branch and opens the client transaction, then fires the
// send-side FSM events.
func (op *sendOp) startTransaction(ctx context.Context) error {
	op.c.mu.Lock()
	op.c.logMessage(outboundLog(op.req))
	op.c.mu.Unlock()
	op.d.captureSIPMessage(captureDirectionOutbound, op.req)

	// Save the INVITE request so a subsequent CANCEL can mirror its
	// Via branch, From-tag, Call-ID, and CSeq number per RFC 3261 §9.1.
	if op.method == sip.INVITE {
		op.c.mu.Lock()
		op.c.addPendingInvite(op.ds, op.req)
		op.c.mu.Unlock()
	}

	// Register the per-branch response channel BEFORE TransactionRequest
	// so the observer can route any response that arrives between
	// transmit and our goroutine starting to read. Buffered to handle
	// burst arrivals from a forking peer (multiple early-dialog finals
	// in rapid succession).
	if v := op.req.Via(); v != nil {
		op.branchID, _ = v.Params.Get("branch")
	}
	op.respChan = make(chan *sip.Response, 32)
	if op.branchID != "" {
		op.d.txObserversMu.Lock()
		op.d.txObservers[op.branchID] = op.respChan
		op.d.txObserversMu.Unlock()
	}

	// The exchange holds only while the fork's offer is what goes out.
	if wire := sdpFromMessage(op.req.ContentType(), op.req.Body()); op.method == sip.INVITE && (op.inDialog || op.offerOnFork) && op.generatedSDP != nil &&
		op.role == SDPRoleOffer && (len(wire) == 0 || !sameAudio(op.generatedSDP, wire)) {
		op.d.dropExchange(op.c, op.ds, op.cseq, dialog.RoleUAC)
	}

	op.d.pinTransport(op.req)
	tx, err := op.d.client.TransactionRequest(ctx, op.req)
	op.txStarted = err == nil
	if err == nil && op.generatedSDP != nil && sameAudio(op.generatedSDP, sdpFromMessage(op.req.ContentType(), op.req.Body())) {
		op.d.noteWish(op.c, op.ds, op.step, op.method == sip.INVITE && !op.inDialog)
	}
	if err != nil {
		// Clean up the saved INVITE — there is no transaction to cancel.
		if op.method == sip.INVITE {
			op.c.mu.Lock()
			op.c.dropPendingInvite(op.ds, op.cseq)
			op.c.mu.Unlock()
			op.d.dropExchange(op.c, op.ds, op.cseq, dialog.RoleUAC)
		}
		if op.branchID != "" {
			op.d.txObserversMu.Lock()
			delete(op.d.txObservers, op.branchID)
			op.d.txObserversMu.Unlock()
		}
		transitionOn(op.ds, dialog.EventTransportFailure)
		return fmt.Errorf("diago %q: TransactionRequest %s: %w", op.d.name, op.method, err)
	}
	op.tx = tx

	// Fire send-side FSM events on the originating dialog.
	fireOnSent(op.ds, op.method, op.inDialog, op.cseq)

	// REFER and NOTIFY (RFC 3515, RFC 6665) move no phase; they log events.
	// Sending a REFER creates its subscription; the UAS side creates it on
	// sending the 2xx.
	switch op.method {
	case sip.REFER:
		// REFER's CSeq is the local subscription identifier per
		// RFC 3515 §2.4.6 (Event: refer;id=<cseq>).
		op.ds.CreateSubscription("refer", cseqNo(op.req))
		op.ds.LogEvent(dialog.EventReferSent)
	case sip.NOTIFY:
		op.ds.LogEvent(dialog.EventNotifySent)
		if ev := sipfragEventFromBody(op.req.Body()); ev != "" {
			op.ds.LogEvent(ev)
		}
	}
	return nil
}

// openGate registers an INVITE's gate; its first final opens it
// (drainResponses).
func (op *sendOp) openGate() {
	op.gateKey = inviteFinalKey{callID: op.id.CallID, cseq: op.cseq}
	if op.method == sip.INVITE {
		op.gate = &inviteGate{done: make(chan struct{}), invite: op.req}
		op.d.inviteFinalsMu.Lock()
		gates := op.d.inviteFinals[op.gateKey.callID]
		if gates == nil {
			gates = make(map[uint32]*inviteGate)
			op.d.inviteFinals[op.gateKey.callID] = gates
		}
		gates[op.gateKey.cseq] = op.gate
		op.d.inviteFinalsMu.Unlock()
	}
}

// drainResponses drains sipgo's tx.Responses(). ClientTx.responses
// is unbuffered and the FSM pass-up is synchronous (transaction_client_tx_fsm.go
// fsmPassUp: select { case <-tx.done; case tx.responses <- lastResp }) —
// failing to drain wedges the FSM goroutine + holds fsmMu, blocking
// subsequent response delivery. Discarded here; the observer is
// authoritative for delivery up to our receive path.
//
// Terminates on tx.Done(); sipgo's delete() closes tx.done but not
// tx.responses (transaction_client_tx.go), so iterating
// `for range tx.Responses()` would leak a goroutine per request.
//
// For an INVITE the first final opens the gate; on WS/WSS a rejected
// transaction is terminated first so a retransmitted final cannot ACK
// again. A gate that never saw a final is dropped here.
func (op *sendOp) drainResponses() {
	webSocket := op.d.isWebSocket()
	txResponses := op.tx.Responses()
	txDone := op.tx.Done()
	pending := op.gate // nil once open
	for {
		select {
		case res := <-txResponses:
			if res != nil && res.StatusCode >= 200 {
				op.endOffer()
			}
			if pending == nil || res == nil || res.StatusCode < 200 {
				continue
			}
			pending.status = res.StatusCode
			pending.final = res
			if webSocket && res.StatusCode >= 300 {
				op.tx.Terminate()
			}
			if inviteGateHooks.beforeRelease != nil {
				inviteGateHooks.beforeRelease()
			}
			close(pending.done)
			pending = nil
		case <-txDone:
			op.endOffer()
			if pending != nil {
				pending.err = errors.New("transaction ended before a final response")
				close(pending.done)
				op.d.inviteFinalsMu.Lock()
				op.d.dropGate(op.gateKey, pending)
				op.d.inviteFinalsMu.Unlock()
			}
			return
		}
	}
}

// drainObserver drains the observer-fed responses (see observeMessage).
// For 2xx responses to INVITE, capture dialog state (To-tag,
// Record-Route, Contact) for subsequent in-dialog requests.
//
// Forking receive side: each response is routed by its To-tag
// to a branch State via EnsureBranch(parent, toTag), so FSM events
// and dialog-state capture land on the right branch even for
// out-of-order finals. Non-forked: EnsureBranch returns the parent
// for the first/only tag (primaryTag parent-adopt), so the path is
// byte-identical to the pre-forking behavior.
//
// Termination: tx.Done() fires when sipgo's FSM reaches Terminated
// (after Timer M / Timer B / Timer K depending on flow). We start a
// short grace on tx.Done() to drain any in-flight observer sends,
// then exit and deregister. Outer ctx.Done() is a backstop for
// long-lived transactions whose owning test ends early. Bounding to
// tx.Done() keeps the observer map from accumulating per-request.
func (op *sendOp) drainObserver(ctx context.Context) {
	// A transaction that ended without a final, or a cancelled run,
	// leaves no exchange open; after a final this is a no-op.
	if op.method == sip.INVITE && (op.inDialog || op.offerOnFork) {
		defer op.d.dropOwnOffer(op.c, op.ds, op.cseq)
	}
	defer func() {
		if op.branchID != "" {
			op.d.txObserversMu.Lock()
			delete(op.d.txObservers, op.branchID)
			op.d.txObserversMu.Unlock()
		}
	}()
	// A byte-identical response is a retransmission (RFC 3261 §17.2,
	// §13.3.1.4): logged for the audit to skip, and dropped. A hash is
	// kept, as an INVITE's drain lives until Timer M.
	op.seed = maphash.MakeSeed()
	op.seen = make(map[uint64]bool)
	var grace <-chan time.Time
	var copiesPending <-chan struct{}
	txDone := op.tx.Done()
	for {
		select {
		case <-ctx.Done():
			// Explicitly terminate the sipgo client TX so its tx.done
			// closes; otherwise the drainer goroutine above stays
			// parked on the unbuffered tx.responses channel until a
			// natural Timer (B / D / M) fires, leaking one goroutine
			// per cancelled request. ctx cancellation alone does NOT
			// propagate into the TX lifetime — sipgo only uses ctx
			// during TransactionRequest setup (client.go,
			// transaction_layer.go).
			op.tx.Terminate()
			op.drainBuffered()
			return
		case <-txDone:
			txDone = nil
			if op.copiesDone != nil {
				copiesPending = op.copiesDone
			} else if grace == nil {
				grace = time.After(100 * time.Millisecond)
			}
		case <-copiesPending:
			copiesPending = nil
			if grace == nil {
				grace = time.After(100 * time.Millisecond)
			}
		case <-grace:
			op.drainBuffered()
			return
		case res := <-op.respChan:
			op.onResponse(res)
		}
	}
}

// onResponse handles one response the observer routed to this request:
// logging and capture, branch resolution, dialog-state and offer-state
// updates, the exchange, then delivery to the steps.
func (op *sendOp) onResponse(res *sip.Response) {
	if res.StatusCode >= 200 {
		// After this response's offer state is settled: steps see it
		// here before sipgo's tx.Responses does.
		defer op.endOffer()
	}
	wire := maphash.String(op.seed, res.String())
	if op.seen[wire] {
		op.c.mu.Lock()
		e := op.d.inboundLog(res)
		e.Retransmit = true
		op.c.logMessage(e)
		op.c.mu.Unlock()
		op.d.captureSIPMessage(captureDirectionInbound, res)
		return
	}
	op.seen[wire] = true
	op.c.mu.Lock()
	if res.StatusCode >= 200 {
		op.c.noteFinal(responseCopyOf(res))
	}
	op.c.logMessage(op.d.inboundLog(res))
	op.c.mu.Unlock()
	if op.gate != nil && res.StatusCode >= 300 {
		op.d.inviteFinalsMu.Lock()
		op.gate.observed = true
		op.d.inviteFinalsMu.Unlock()
	}
	op.d.captureSIPMessage(captureDirectionInbound, res)
	recordChallenge(op.ds, op.method, res)

	// Resolve which branch State this response belongs to.
	// Tagless responses (e.g. 100 Trying) route to the parent. Only an
	// INVITE outside a dialog forks: a re-INVITE's To-tag is the peer's,
	// which names no branch when this side answered the call.
	respDialog := op.ds
	var toTag string
	if op.method == sip.INVITE && !op.inDialog {
		toTag = tagOf(res.To())
		if toTag != "" {
			op.c.mu.Lock()
			if b := op.c.dialogs.EnsureBranch(op.parentName, toTag); b != nil {
				respDialog = b
			}
			op.c.mu.Unlock()
		}
	}

	if op.method == sip.INVITE && res.StatusCode >= 200 && res.StatusCode < 300 {
		captureDialogState(respDialog, op.req, res)
		// Promote the answered branch so the parent name now
		// resolves to it; subsequent in-dialog ACK/BYE build
		// from its tags/RouteSet/RemoteURI. No-op for non-
		// forked / branch-zero.
		if toTag != "" {
			op.c.mu.Lock()
			op.c.dialogs.Promote(op.parentName, toTag)
			op.c.mu.Unlock()
		}
	}
	// A tagged 1xx makes an early dialog (RFC 3261 §12.2): Established
	// waits for the 2xx, but PRACK and UPDATE (RFC 3262, RFC 3311 §5.1)
	// build in-dialog from these fields.
	if op.method == sip.INVITE && res.StatusCode >= 100 && res.StatusCode < 200 && toTag != "" {
		captureEarlyDialogFromResponse(respDialog, res)
	}
	// A reliable 1xx (Require: 100rel, RSeq) is kept for the PRACK's RAck
	// (RFC 3262 §7.2) and logged as EventReliableProvisional.
	if op.method == sip.INVITE && res.StatusCode >= 100 && res.StatusCode < 200 {
		captureInboundReliableProvisional(respDialog, op.req, res)
	}
	// O/A state moves on respDialog, not Active(); an invalid role with a
	// body logs EventSdpRoleViolation. The role rides incomingMsg, so
	// matchMsg applies RemoteSDP against the state before this response, in
	// the step's goroutine rather than racing MonitorBackground. SDP in an
	// unreliable 18x is a preview (RFC 6337 §3.1.1) and moves no O/A state;
	// early media still applies it before RTP arms.
	resSDP := sdpFromMessage(res.ContentType(), res.Body())
	roleBody := resSDP
	if op.method == sip.INVITE && res.StatusCode > 100 && res.StatusCode < 200 {
		if _, reliable := reliableProvisional(res); !reliable {
			roleBody = nil
		}
	}
	respRole := applyInboundSDPRole(respDialog, DirectionInbound, string(op.method), res.StatusCode, roleBody)
	op.d.noteInboundSDP(op.c, respDialog, resSDP, false)
	op.d.checkICERestart(op.c, respRole, resSDP)
	success := res.StatusCode >= 200 && res.StatusCode < 300
	// A 2xx offer is owed its answer by the ACK, which takes this.
	if op.method == sip.INVITE && success && respRole == SDPRoleOffer && len(resSDP) > 0 && respDialog != nil {
		respDialog.SetOfferIn2xx(cseqNo(res))
	}
	// The final for the transaction that sent an offer or answer settles
	// its snapshot: a 2xx clears it, and a 3xx-6xx rolls O/A state back so
	// the next INVITE can offer (RFC 3264 §5.6).
	if respDialog != nil && res.StatusCode >= 200 {
		respCSeq := cseqNo(res)
		switch {
		case res.StatusCode >= 200 && res.StatusCode < 300:
			// Keyed, so a 2xx for another transaction leaves an
			// in-flight INVITE, PRACK or UPDATE's snapshot alone.
			respDialog.ClearOfferSnapshot(respCSeq, string(op.method))
		case res.StatusCode >= 300:
			respDialog.RollbackOfferIfPending(respCSeq, string(op.method))
		}
		// Kept only when the offer was answered, by this 2xx or a
		// reliable 18x: a 2xx that never answered leaves media as is.
		if op.method == sip.INVITE {
			op.c.settleOfferSDP(op.req, res.StatusCode, respDialog.InviteOACompleted())
		}
	}
	// Clean up saved INVITE on any final response (2xx-6xx) — the
	// transaction is complete and no further CANCEL is meaningful.
	// Keyed by the parent pointer captured at send time; multiple
	// branch finals make this a (safe) repeated no-op delete.
	// A re-INVITE's final, or a new dialog's that offered on a fork,
	// settles its exchange before the step sees it: a 2xx answer
	// commits, a 2xx offer (to a bodyless one) opens the exchange its
	// ACK answers, anything else drops ours.
	if op.method == sip.INVITE && (op.inDialog || op.offerOnFork || op.newDialogMedia) && res.StatusCode >= 200 {
		switch {
		case success && len(resSDP) > 0 && respRole == SDPRoleAnswer:
			op.d.commitOnAnswer(op.c, op.ds, cseqNo(res), dialog.RoleUAC, resSDP)
		case success && len(resSDP) > 0 && respRole == SDPRoleOffer:
			op.d.dropOwnOffer(op.c, op.ds, cseqNo(res))
			// A new dialog's exchange is the answered branch's, which the
			// ACK is built on once promoted.
			xds := op.ds
			if op.newDialogMedia {
				xds = respDialog
			}
			op.d.openAnswerExchange(op.c, xds, cseqNo(res), dialog.RoleUAC, resSDP, op.newDialogMedia)
		default:
			op.d.dropOwnOffer(op.c, op.ds, cseqNo(res))
		}
	}
	if op.method == sip.INVITE && res.StatusCode >= 200 {
		op.c.mu.Lock()
		op.c.dropPendingInvite(op.ds, cseqNo(res))
		// Before the step can see the final, so its ACK step
		// finds it.
		op.c.noteInviteFinal(msgCallID(res), cseqNo(res))
		op.c.mu.Unlock()
	}
	fireOnReceived(respDialog, op.method, res, op.inDialog)
	op.d.resolveInboundCall(msgCallID(res)).incoming <- incomingMsg{response: res, sdpRole: respRole}
}

// drainBuffered reads everything still buffered in respChan with no
// blocking. Used on the grace-elapsed exit path so a response that
// landed in the buffer during the grace window is not dropped just
// because the runtime's select picked <-grace over <-respChan.
func (op *sendOp) drainBuffered() {
	for {
		select {
		case res := <-op.respChan:
			op.onResponse(res)
		default:
			return
		}
	}
}

// retransmit writes step.Retransmit byte-exact copies of req straight to
// the transport, RetransmitDelay before each: a copy through the client
// transaction would be a new transaction. It stops with the step's context
// or the endpoint's.
func (d *Diago) retransmit(ctx context.Context, c *call, step types.Step, req *sip.Request) error {
	// The endpoint's end stops it too: Stop waits for it (copyWriters).
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if d.ctx != nil {
		defer context.AfterFunc(d.ctx, cancel)()
	}
	for range step.Retransmit {
		timer := time.NewTimer(step.RetransmitDelay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
		if retransmitHooks.beforeWrite != nil {
			retransmitHooks.beforeWrite()
		}
		copyReq := req.Clone()
		if err := d.client.WriteRequest(copyReq, func(*sipgo.Client, *sip.Request) error { return nil }); err != nil {
			return fmt.Errorf("diago %q: retransmit %s: %w", d.name, req.Method, err)
		}
		entry := outboundLog(copyReq)
		entry.Retransmit = true
		c.mu.Lock()
		c.logMessage(entry)
		c.lastCopyAt = time.Now()
		c.mu.Unlock()
		d.captureSIPMessage(captureDirectionOutbound, copyReq)
	}
	return nil
}

// sendCancel constructs and transmits a CANCEL for the active dialog's
// pending INVITE, per RFC 3261 §9.1. The CANCEL mirrors the INVITE's
// Recipient, top Via (same branch — critical for transaction matching),
// From (with tag), To (without tag, since CANCEL is pre-answer), Call-ID,
// and CSeq number. Without these mirrored identifiers the proxy's
// transaction layer cannot match the CANCEL to the INVITE and drops it.
func (d *Diago) sendCancelOn(ctx context.Context, c *call) error {
	c.mu.Lock()
	originDialog := c.dialogs.Active()
	var invite *sip.Request
	if originDialog != nil {
		invite = c.latestPendingInvite(originDialog)
	}
	c.mu.Unlock()

	if invite == nil {
		return fmt.Errorf("diago %q: CANCEL with no pending INVITE on active dialog", d.name)
	}

	cancel := buildCancelRequest(invite)

	c.mu.Lock()
	c.logMessage(outboundLog(cancel))
	c.mu.Unlock()
	d.captureSIPMessage(captureDirectionOutbound, cancel)

	d.applyHostOverride(cancel)
	d.captureLastSent(c, cancel, nil)
	d.pinTransport(cancel)
	if err := d.awaitObservedFinals(ctx); err != nil {
		return err
	}

	tx, err := d.client.TransactionRequest(ctx, cancel)
	if err != nil {
		transitionOn(originDialog, dialog.EventTransportFailure)
		return fmt.Errorf("diago %q: TransactionRequest CANCEL: %w", d.name, err)
	}

	// Fire EventCancelled on the originating dialog (sender-side event).
	transitionOn(originDialog, dialog.EventCancelled)

	// Pump CANCEL responses (typically 200 OK) into the inbound queue
	// so Expect() can see them. sipgo's ClientTx.delete() closes tx.done
	// but NOT tx.responses, so `for res := range tx.Responses()` would
	// park forever — terminate explicitly on tx.Done() (and tx.Terminate
	// the underlying TX on outer ctx cancel so tx.done fires).
	go func() {
		txResponses := tx.Responses()
		txDone := tx.Done()
		for {
			select {
			case <-ctx.Done():
				tx.Terminate()
				return
			case <-txDone:
				return
			case res := <-txResponses:
				c.mu.Lock()
				if res.StatusCode >= 200 {
					c.noteFinal(responseCopyOf(res))
				}
				c.logMessage(d.inboundLog(res))
				c.mu.Unlock()
				d.captureSIPMessage(captureDirectionInbound, res)
				d.resolveInboundCall(msgCallID(res)).incoming <- incomingMsg{response: res}
			}
		}
	}()

	return nil
}

// buildCancelRequest constructs a CANCEL request per RFC 3261 §9.1 that
// mirrors the INVITE it cancels. Equivalent to sipgo's internal
// newCancelRequest, copied here because that function is unexported.
func buildCancelRequest(invite *sip.Request) *sip.Request {
	cancel := sip.NewRequest(sip.CANCEL, invite.Recipient)
	cancel.SipVersion = invite.SipVersion

	// Top Via — SAME branch as INVITE so the proxy's transaction layer
	// matches per RFC 3261 §17.1.1.3.
	if via := invite.Via(); via != nil {
		cancel.AppendHeader(sip.HeaderClone(via))
	}
	sip.CopyHeaders("Route", invite, cancel)

	maxFwd := sip.MaxForwardsHeader(70)
	cancel.AppendHeader(&maxFwd)

	if h := invite.From(); h != nil {
		cancel.AppendHeader(sip.HeaderClone(h))
	}
	if h := invite.To(); h != nil {
		cancel.AppendHeader(sip.HeaderClone(h))
	}
	if h := invite.CallID(); h != nil {
		cancel.AppendHeader(sip.HeaderClone(h))
	}
	if h := invite.CSeq(); h != nil {
		cloned, ok := sip.HeaderClone(h).(*sip.CSeqHeader)
		if ok {
			cloned.MethodName = sip.CANCEL
			cancel.AppendHeader(cloned)
		}
	}

	cancel.SetTransport(invite.Transport())
	cancel.SetSource(invite.Source())
	cancel.SetDestination(invite.Destination())
	// Preserve local-bind address so the transport layer picks the same
	// connection/socket for CANCEL as was used for the INVITE. Critical
	// on reliable transports (TCP/TLS) where connection identity matters.
	cancel.Laddr = invite.Laddr

	return cancel
}

// fireOnSent transitions the originating dialog FSM after a successfully-sent request.
func fireOnSent(ds *dialog.State, method sip.RequestMethod, wasInDialog bool, cseq uint32) {
	switch method {
	case sip.INVITE:
		if wasInDialog {
			if ds != nil {
				_ = ds.EnterUpdate(dialog.EventReInviteSent, cseq)
			}
		} else {
			transitionOn(ds, dialog.EventInviteSent)
		}
	case sip.BYE:
		transitionOn(ds, dialog.EventBye)
	case sip.CANCEL:
		transitionOn(ds, dialog.EventCancelled)
	case sip.PRACK:
		// Logged only: a PRACK lives inside the dialog's phase,
		// usually PhaseEarly.
		ds.LogEvent(dialog.EventPrackSent)
	case sip.UPDATE:
		// Logged only: an UPDATE moves no phase.
		ds.LogEvent(dialog.EventUpdateSent)
	}
}

// fireOnReceived transitions the originating dialog FSM based on a received
// response. origMethod is the method of the request the response answers;
// wasInDialog is whether the request was sent in an established dialog
// (re-INVITE vs initial INVITE distinction).
func fireOnReceived(ds *dialog.State, origMethod sip.RequestMethod, res *sip.Response, wasInDialog bool) {
	status := res.StatusCode
	switch origMethod {
	case sip.INVITE:
		switch {
		case status >= 100 && status < 200:
			// Use the specific 100/180/183 event for richer FSM
			// observability; falls back to coarse EventEarlyMedia
			// (PhaseEarly) for 181/182/189/unrecognized.
			_ = dialog.FireProvisional(ds, status)
		case status >= 200 && status < 300:
			if wasInDialog {
				// Re-INVITE 2xx: held vs resumed depends on the
				// negotiated SDP direction in the response (RFC 3264
				// — answer wins).
				if !ds.OwnsUpdate(dialog.RoleUAC, cseqNo(res)) {
					break
				}
				if directionIsHeld(sdpFromMessage(res.ContentType(), res.Body())) {
					transitionOn(ds, dialog.EventHeld)
				} else {
					transitionOn(ds, dialog.EventResumed)
				}
			} else {
				// Initial-INVITE 2xx received — phase goes to
				// PhaseAnswering. UAC's ACK send completes the
				// establishment via EventAckSent → PhaseAnswered.
				transitionOn(ds, dialog.EventAnswered)
			}
		case wasInDialog && status >= 300 && status != 408 && status != 481:
			// A failed re-INVITE (487 included) leaves the dialog as it was
			// (RFC 3261 §14.1); 408 and 481 end it and are not modeled.
			if ds.OwnsUpdate(dialog.RoleUAC, cseqNo(res)) {
				transitionOn(ds, dialog.EventReInviteRejected)
			}
		case status == 487:
			// A 487 confirms the CANCEL: PhaseCancelling to the
			// terminal PhaseCancelled.
			transitionOn(ds, dialog.EventCancelConfirmed)
		case status == 488 || status == 491:
			transitionOn(ds, dialog.EventErrorResponse)
		case (status == 401 || status == 407) && !wasInDialog:
			// No dialog formed; the credentialed retry starts over.
			transitionOn(ds, dialog.EventChallenged)
			ds.ResetChallenged()
		case status >= 300:
			transitionOn(ds, dialog.EventErrorResponse)
		}
	case sip.BYE:
		if status >= 200 && status < 300 {
			transitionOn(ds, dialog.EventByeOK)
		}
	case sip.REFER:
		// Logged only: the subscription's state comes from the NOTIFY's
		// Subscription-State (RFC 6665 §4.1.3), not the 2xx to REFER.
		switch {
		case status >= 200 && status < 300:
			ds.LogEvent(dialog.EventReferAccepted)
		case status >= 300:
			ds.LogEvent(dialog.EventReferRejected)
		}
	case sip.NOTIFY:
		// 2xx-to-NOTIFY is transport acknowledgement only. Failure
		// (4xx-6xx) is observability — the notifier learns its
		// subscription target rejected the NOTIFY.
		if status >= 300 {
			ds.LogEvent(dialog.EventNotifyFailed)
		}
	case sip.PRACK:
		// A 2xx acknowledges the PRACK; a non-2xx (481 on a RAck
		// mismatch) is unusual.
		if status >= 200 && status < 300 {
			ds.LogEvent(dialog.EventPrackAcked)
		}
	case sip.UPDATE:
		switch {
		case status >= 200 && status < 300:
			ds.LogEvent(dialog.EventUpdateAccepted)
		case status >= 300:
			ds.LogEvent(dialog.EventUpdateRejected)
		}
	}
}

// captureDialogState extracts dialog identifiers from a 2xx response to an
// INVITE and writes them onto the SPECIFIED dialog state so subsequent
// in-dialog requests (BYE, re-INVITE) include the correct To-tag, Route
// set, and R-URI. The state must be the dialog that originated the
// request (captured at send time) — using d.currentCall.dialogs.Active() here would
// race with SetDialog calls that occurred between send and response.
func captureDialogState(ds *dialog.State, req *sip.Request, res *sip.Response) {
	if ds == nil {
		return
	}
	// We sent the INVITE: our tag is From's, the peer's is To's, and the
	// Route set is Record-Route reversed (RFC 3261 §12.1.2).
	localTag, remoteTag, remoteURI, routeSet := peerIdentity(res)
	slices.Reverse(routeSet)

	// Atomic write through State.identityMu — the response goroutine
	// otherwise races with sendRequest reading these fields to build
	// in-dialog requests on the same State.
	ds.CaptureFromResponse(localTag, remoteTag, remoteURI, routeSet)
}

// reliableProvisional reports a 1xx sent reliably (RFC 3262) and its RSeq:
// Require carries 100rel and RSeq is 1 to 2^32-1 (§7.1). Any other RSeq
// cannot be PRACKed (the PRACK builder reads zero as none).
func reliableProvisional(res *sip.Response) (uint32, bool) {
	h := res.GetHeader("RSeq")
	if h == nil || !optionTagPresent(res, "Require", "100rel") {
		return 0, false
	}
	rseq, err := strconv.ParseUint(strings.TrimSpace(h.Value()), 10, 32)
	if err != nil || rseq == 0 {
		return 0, false
	}
	return uint32(rseq), true
}

// captureInboundReliableProvisional keeps a reliable 1xx's RSeq on the
// dialog for the PRACK's RAck (RFC 3262 §7.2) and logs
// EventReliableProvisional; an unreliable 1xx is ignored.
func captureInboundReliableProvisional(ds *dialog.State, req *sip.Request, res *sip.Response) {
	if ds == nil || res == nil || req == nil {
		return
	}
	rseq, ok := reliableProvisional(res)
	if !ok {
		return
	}
	ds.SetLastReceivedRSeq(rseq, cseqNo(req), string(req.Method))
	ds.LogEvent(dialog.EventReliableProvisional)
}

// captureEarlyDialogFromResponse captures the early-dialog identifiers
// from a tagged 1xx response on the UAC side (RFC 3261 §12.2). Flips
// earlyDialog=true so subsequent PRACK/UPDATE/re-INVITE in the
// early-dialog state can build via the in-dialog code path with the
// captured To-tag, RemoteURI, and RouteSet. Established stays false
// until the 2xx (set by captureDialogState).
//
// Skips when the dialog is already Established (a late 1xx after a
// captured 2xx would otherwise regress identity fields).
func captureEarlyDialogFromResponse(ds *dialog.State, res *sip.Response) {
	if ds == nil || res == nil {
		return
	}
	if ds.Identity().Established {
		return
	}
	// UAC direction: Record-Route reversed per RFC 3261 §12.1.2.
	localTag, remoteTag, remoteURI, routeSet := peerIdentity(res)
	slices.Reverse(routeSet)
	// Use CaptureFromResponse but immediately undo the Established
	// flip — we want early-dialog identity without claiming
	// established. The atomic write under identityMu prevents partial
	// reads; SetEstablished(false) + SetEarlyDialog(true) finishes
	// the state.
	ds.CaptureFromResponse(localTag, remoteTag, remoteURI, routeSet)
	ds.SetEstablished(false)
	ds.SetEarlyDialog(true)
}

// applyHostOverride checks if the request destination contains a hostname
// in the host overrides map and, if so, replaces it with the known IP via
// SetDestination. This lets in-dialog requests (ACK, BYE) reach hosts
// whose DNS names don't resolve in the test environment.
func (d *Diago) applyHostOverride(req *sip.Request) {
	if len(d.hostOverrides) == 0 {
		return
	}
	dest := req.Destination()
	host, port, err := net.SplitHostPort(dest)
	if err != nil {
		return
	}
	if ip, ok := d.hostOverrides[host]; ok {
		req.SetDestination(net.JoinHostPort(ip, port))
	}
}

// resolveTarget resolves a participant name to an address using the target
// resolver function or the config's Target field.
func (d *Diago) resolveTarget(name string) string {
	if d.resolveTargetFn != nil {
		if addr := d.resolveTargetFn(name); addr != "" {
			return addr
		}
	}
	return d.cfg.Target
}

// nextCSeq returns the next CSeq value and increments the counter on
// the active dialog. CSeq read+write goes through State.identityMu;
// d.mu is no longer used here because the counter belongs to State,
// not to the endpoint struct.
func (d *Diago) nextCSeqOn(c *call) uint32 {
	ds := c.dialogs.Active()
	return ds.NextCSeq()
}

// generateSelfSignedCert returns an in-memory self-signed TLS certificate
// for an endpoint's inbound listener. Every TLS-capable Diago endpoint
// gets one regardless of expected client/server role — UAC endpoints can
// still receive inbound TLS connections for in-dialog requests.
// authUser is the digest username and the REGISTER address-of-record user:
// auth_user, else the participant name.
func (d *Diago) authUser() string {
	if d.cfg.AuthUser != "" {
		return d.cfg.AuthUser
	}
	return strings.ToLower(d.name)
}

// recordChallenge keeps a 401/407 on the dialog so the next request for the
// same method can answer it. ACK and CANCEL draw no challenge.
func recordChallenge(ds *dialog.State, method sip.RequestMethod, res *sip.Response) {
	if ds == nil || method == sip.ACK || method == sip.CANCEL {
		return
	}
	var name string
	var proxy bool
	switch res.StatusCode {
	case 401:
		name = "WWW-Authenticate"
	case 407:
		name, proxy = "Proxy-Authenticate", true
	default:
		return
	}
	if h := res.GetHeader(name); h != nil {
		ds.SetChallenge(string(method), proxy, h.Value())
	}
}

// applyCredentials adds Authorization or Proxy-Authorization to req when the
// dialog holds a challenge for its method and the participant has a
// password. Each nonce is answered once per method (RFC 3261 §22.2 resends
// once); an explicit header of the same name on the step wins, so the
// computed one is never added beside it.
func (d *Diago) applyCredentials(ds *dialog.State, step types.Step, req *sip.Request) error {
	if ds == nil || d.cfg.AuthPass == "" {
		return nil
	}
	method := string(req.Method)
	if method == "ACK" || method == "CANCEL" {
		return nil
	}
	ch, ok := ds.TakeChallenge(method)
	if !ok {
		return nil
	}
	name := "Authorization"
	if ch.Proxy {
		name = "Proxy-Authorization"
	}
	for k := range step.Headers {
		if strings.EqualFold(k, name) {
			return nil
		}
	}
	nonce, value, err := digestHeaderValue(ch.Value, method, req.Recipient.String(), d.authUser(), d.cfg.AuthPass, "", req.Body())
	if err != nil {
		return err
	}
	if !ds.AnswerNonce(method + " " + nonce) {
		return nil
	}
	req.AppendHeader(sip.NewHeader(name, value))
	return nil
}

// digestHeaderValue computes the credentials for a digest challenge value
// (RFC 2617 §3.2.2) and returns the nonce it answers. body feeds
// qop=auth-int. cnonce is for tests; empty means random.
func digestHeaderValue(challenge, method, uri, user, pass, cnonce string, body []byte) (nonce, value string, err error) {
	chal, err := digest.ParseChallenge(challenge)
	if err != nil {
		return "", "", fmt.Errorf("parse challenge %q: %w", challenge, err)
	}
	cred, err := digest.Digest(chal, digest.Options{
		Method: method, URI: uri, Username: user, Password: pass, Count: 1, Cnonce: cnonce,
		GetBody: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil },
	})
	if err != nil {
		return "", "", err
	}
	return chal.Nonce, cred.String(), nil
}

// failureAck is the ACK sipgo's INVITE transaction sends to a non-2xx final,
// as its unexported newAckRequestNon2xx builds it (RFC 3261 §17.1.1.3).
func failureAck(invite *sip.Request, final *sip.Response) *sip.Request {
	ack := sip.NewRequest(sip.ACK, *invite.Recipient.Clone())
	ack.SipVersion = invite.SipVersion
	sip.CopyHeaders("Via", invite, ack)
	sip.CopyHeaders("Route", invite, ack)
	maxForwards := sip.MaxForwardsHeader(70)
	ack.AppendHeader(&maxForwards)
	sip.CopyHeaders("From", invite, ack)
	sip.CopyHeaders("To", final, ack)
	sip.CopyHeaders("Call-ID", invite, ack)
	sip.CopyHeaders("CSeq", invite, ack)
	if cseq := ack.CSeq(); cseq != nil {
		cseq.MethodName = sip.ACK
	}
	sip.CopyHeaders("Contact", invite, ack)
	ack.SetBody(nil)
	ack.SetTransport(invite.Transport())
	ack.SetSource(invite.Source())
	ack.SetDestination(invite.Destination())
	ack.Laddr = invite.Laddr
	return ack
}
