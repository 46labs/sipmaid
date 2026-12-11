package endpoint

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/capture"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/stirshaken"
	"github.com/46labs/sipmaid/pkg/types"
)

// LoggedMessage records a SIP message seen by an endpoint (inbound or outbound).
type LoggedMessage struct {
	Direction string // "inbound" or "outbound"
	Method    string // SIP method (INVITE, BYE, ACK) or empty for responses
	Status    int    // Status code for responses, 0 for requests
	Consumed  bool   // True if a test step accounted for this message
	// Retransmit marks an exact copy written by @retransmit. No step
	// accounts for it, so the audit skips it.
	Retransmit bool
	// Auto marks a session refresh, its 200 and its ACK, or an OPTIONS and
	// its reply, answered without a step (@session.refresh answer,
	// @options.answer). The audit skips it.
	Auto bool
	// Probe marks an OPTIONS @options.answer handled, and its reply: no
	// activity for the audit's quiet wait.
	Probe bool
	// CSeq is an inbound message's CSeq, for the audit to name it.
	CSeq string
	// Headers and RequestURI are an inbound message's, kept only while
	// LogHeaders is on (@assert.every).
	Headers    map[string]string
	RequestURI string
}

// incomingMsg wraps a received SIP message (request or response) along with
// the server transaction that can be used to send a response.
//
// sdpRole is the SDP role decided at receipt, before the O/A state moved:
// matchMsg gates RemoteSDP on it, against that earlier state and without
// racing MonitorBackground. SDPRoleNone means no role was decided and
// nothing is gated.
type incomingMsg struct {
	request  *sip.Request
	response *sip.Response
	tx       sip.ServerTransaction
	sdpRole  SDPRole
	// failureAck marks an ACK to a non-2xx final, part of the INVITE
	// server transaction (RFC 3261 §17.2.1): it carries no answer and
	// arms no media.
	failureAck bool
}

// Diago is a SIP endpoint backed by the sipgo library: one socket, one
// user agent, and the calls on them. Its Endpoint methods are the embedded
// Session's, the one driving currentCall; Start, Stop and the endpoint-wide
// setters are its own.
type Diago struct {
	*Session
	name string
	cfg  types.Participant

	logHeaders  atomic.Bool // LogHeaders
	trackRTP    atomic.Bool // TrackRTP
	trackFrames atomic.Bool // TrackFrames
	sendLedger  *SendLedger // SetSendLedger
	refreshes   atomic.Bool // AnswerRefreshes

	optionsAnswer atomic.Int32 // AnswerOptions
	optionsMu     sync.Mutex
	optionsClaims []*optionsClaim // ClaimOptions, oldest first

	// Inbound TLS config used by the SIP server (UAS-role handshakes).
	inboundTLSConfig *tls.Config

	ua     *sipgo.UserAgent
	client *sipgo.Client
	server *sipgo.Server

	// wssLaddr is the address a wss request dials from when the endpoint
	// holds no WebSocket (host, ephemeral port); wssConnKey is the live
	// WebSocket's local address once one exists. See wssRequestLaddr.
	// Guarded by mu.
	wssLaddr   sip.Addr
	wssConnKey string

	resolveTargetFn func(string) string
	hostOverrides   map[string]string // hostname -> IP for DNS bypass

	// mu guards the endpoint's mutable per-call state (currentCall's maps,
	// buffers, and transaction tables) and the tx-observer map below.
	mu sync.Mutex

	// currentCall is the call the runner drives (the functional/1:1 handle)
	// and the embedded Session's call. Never nil after NewDiago. See call.go.
	// Only tests replace it after Start (setCurrentCall); sipgo goroutines
	// read it through current().
	currentCall *call

	// calls is the endpoint's Call-ID -> owning call registry, populated as
	// calls learn their Call-ID. In the 1:1 functional path it holds the one
	// currentCall; the benchmark holds many. Guarded by callsMu.
	callsMu sync.Mutex
	calls   map[string]*call

	// mediaIP is the local IP media sessions bind to (captured at Start).
	// OpenCall uses it to create a per-call media session on its own port.
	mediaIP net.IP

	// advHost and advPort are the address this endpoint ADVERTISES in Via,
	// Contact, and From, and as the sipgo client/user-agent hostname. They
	// come from cfg.AdvertiseSIP and fall back to the bind host and port,
	// so they equal the bind address unless a scenario splits them. Every
	// advertised value reads these; net.SplitHostPort(d.cfg.Bind) remains
	// only where the real socket address is meant.
	advHost string
	advPort int

	// advMediaIP is the IP advertised in the SDP c= and o= lines. From
	// cfg.AdvertiseMedia, falling back to the bind host (= mediaIP).
	advMediaIP net.IP

	// onNewCall, when set, puts the endpoint in server mode: each inbound
	// initial INVITE for an unregistered Call-ID server-creates a call and
	// invokes this handler (in a goroutine) with its Session. The benchmark
	// UAS sets it to run an autonomous responder.
	onNewCall func(*Session)

	// captureWriter is the per-endpoint pcap writer set by SetCapture.
	// atomic.Pointer for lock-free hot-path reads (SIP, RTP, RTCP all
	// fire frequently); replacement via SetCapture is safe at any time
	// without racing readers.
	captureWriter atomic.Pointer[capture.Writer]

	// acceptedTLS is each accepted connection's handshake by peer address;
	// lastSentTLSState the last one this endpoint dialed. Guarded by d.mu.
	acceptedTLS      map[string]*tls.ConnectionState
	lastSentTLSState *tls.ConnectionState

	// STIR/SHAKEN identity signing / verification state, populated by
	// the loader at Start time when the corresponding Participant fields
	// are set. nil means signing/verification is disabled for this endpoint.
	stirSignKey      *ecdsa.PrivateKey
	stirCertURL      string
	stirAttest       string // SHAKEN attestation "A"/"B"/"C", empty = plain RFC 8224
	stirTrustAnchors *x509.CertPool
	stirChain        []*x509.Certificate   // local cert chain, leaf first, served via the cert URL for verifiers
	stirFetch        stirshaken.Fetcher    // remote cert URLs; nil is stirshaken.HTTPFetchCert
	stirAnchors      []*x509.Certificate   // the trust anchors, which may sign a CRL
	stirCRL          stirshaken.CRLFetcher // nil is stirshaken.FetchCRL

	// txObservers buffers INVITE responses keyed by the request's Via
	// branch ID. Set up by sendRequest before TransactionRequest fires,
	// torn down when the outer ctx cancels. Bypasses sipgo's client TX
	// FSM (which silently drops 1xx after the FSM transitions to
	// Accepted on the first 2xx — RFC 6026 §7.2, see fork test gap).
	txObservers   map[string]chan *sip.Response
	txObserversMu sync.Mutex

	// inviteFinals holds one gate per sent INVITE (see inviteGate).
	// Endpoint-wide: concurrent calls share the endpoint's socket.
	inviteFinals   map[string]map[uint32]*inviteGate // Call-ID → CSeq
	inviteFinalsMu sync.Mutex

	cancel context.CancelFunc
	// ctx is the cancellable context derived from Start's caller; used
	// by background goroutines (CN generator, etc.) so they unblock
	// the moment Stop() runs without each goroutine needing its own
	// shutdown channel.
	ctx context.Context
	// countCopies enables arrival counting and repeat tracking (see
	// CountCopies).
	countCopies atomic.Bool
	// listenDone is closed by the serve goroutine once the listener's
	// socket is closed. Stop() waits on it so callers (especially
	// integration tests recycling bind ports back-to-back) can
	// synchronize on "this endpoint has truly released its port" rather
	// than just "Stop has been called."
	listenDone chan struct{}

	// cnDone is closed by the CN goroutine when it returns; Stop()
	// waits on it before closing the RTP session so no CN write fires
	// against a closed pion writer. Nil when SendCN is disabled.
	cnDone chan struct{}
}

// RequestCopy identifies a request on the wire for @assert.copies: a
// retransmission repeats all three.
type RequestCopy struct {
	Branch string
	CSeq   uint32
	Method string
}

// requestCopyOf keys req by its top Via branch, CSeq and method.
func requestCopyOf(req *sip.Request) RequestCopy {
	var branch string
	if via := req.Via(); via != nil {
		branch, _ = via.Params.Get("branch")
	}
	return RequestCopy{Branch: branch, CSeq: cseqNo(req), Method: string(req.Method)}
}

// responseCopyOf is the identity of the request res answers, as res carries
// it: its top Via branch, CSeq number and CSeq method.
func responseCopyOf(res *sip.Response) RequestCopy {
	rc := RequestCopy{CSeq: cseqNo(res)}
	if via := res.Via(); via != nil {
		rc.Branch, _ = via.Params.Get("branch")
	}
	if cs := res.CSeq(); cs != nil {
		rc.Method = string(cs.MethodName)
	}
	return rc
}

// ResponseCopy identifies a response on the wire for @assert.copies: the
// request it answers, its status code (a request's 1xx and final share its
// branch), its To-tag (forked responses from different branches carry
// different ones) and, on a reliable 1xx, its RSeq (a new reliable 1xx takes
// a new one, RFC 3262 §7.1). A retransmission repeats all of them. Two
// unreliable 1xx with one status and To-tag (a 183 without SDP, then one
// with) share a key: nothing in the key tells them apart from a repeat.
type ResponseCopy struct {
	RequestCopy
	Status int
	ToTag  string
	RSeq   uint32
}

// responseKeyOf keys res by the request it answers, its status code, its
// To-tag and, when sent reliably, its RSeq.
func responseKeyOf(res *sip.Response) ResponseCopy {
	key := ResponseCopy{RequestCopy: responseCopyOf(res), Status: res.StatusCode}
	if to := res.To(); to != nil {
		key.ToTag, _ = to.Params.Get("tag")
	}
	if res.IsProvisional() {
		key.RSeq, _ = reliableProvisional(res)
	}
	return key
}

// countArrival records a request as the transport read it, before sipgo's
// server transaction absorbs a retransmission.
func (d *Diago) countArrival(req *sip.Request) {
	if !d.countCopies.Load() {
		return
	}
	key := requestCopyOf(req)
	if key.Branch == "" {
		return
	}
	c := d.resolveInboundCall(msgCallID(req))
	c.mu.Lock()
	if c.arrivals == nil {
		c.arrivals = make(map[RequestCopy]int)
	}
	c.arrivals[key]++
	c.mu.Unlock()
}

// countResponseArrival records a response as the transport read it: a
// retransmitted 2xx included, which the send drops as a repeat, and one
// arriving after the client transaction ended, which reaches no step.
func (d *Diago) countResponseArrival(res *sip.Response) {
	if !d.countCopies.Load() {
		return
	}
	key := responseKeyOf(res)
	if key.Branch == "" {
		return
	}
	c := d.resolveInboundCall(msgCallID(res))
	c.mu.Lock()
	if c.responseArrivals == nil {
		c.responseArrivals = make(map[ResponseCopy]int)
	}
	c.responseArrivals[key]++
	c.mu.Unlock()
}

// CountCopies turns on arrival counting for RequestCopies and
// ResponseCopies, and keeps what a @retransmit step copies or takes. Off
// by default: it costs a hash per message.
func (d *Diago) CountCopies() { d.countCopies.Store(true) }

// forkParentName returns the fork-group parent dialog name for ds.
// For a branch State (ForkParent set), returns ForkParent — that is
// the visible parent name (the branch's own Name is "parent#tag"). For
// a non-branched State, returns ds.Name. Empty when ds is nil. Used by
// sendResponse/matchMsg to scope @branch operations to the originating
// dialog rather than a possibly-switched d.currentCall.dialogs.ActiveName().
func forkParentName(ds *dialog.State) string {
	if ds == nil {
		return ""
	}
	if ds.ForkParent != "" {
		return ds.ForkParent
	}
	return ds.Name
}

// NewDiago creates a new Diago endpoint with the given name.
func NewDiago(name string) *Diago {
	d := &Diago{
		name:         name,
		txObservers:  make(map[string]chan *sip.Response),
		inviteFinals: make(map[string]map[uint32]*inviteGate),
		currentCall:  newCall(),
		calls:        make(map[string]*call),
	}
	d.Session = &Session{d: d, c: d.currentCall}
	return d
}

// registerCall indexes c under callID so inbound messages carrying that
// Call-ID resolve to it. No-op for an empty Call-ID; idempotent.
func (d *Diago) registerCall(callID string, c *call) {
	if callID == "" {
		return
	}
	d.callsMu.Lock()
	d.calls[callID] = c
	d.callsMu.Unlock()
}

// callByID returns the call registered under callID, if any.
func (d *Diago) callByID(callID string) (*call, bool) {
	d.callsMu.Lock()
	c, ok := d.calls[callID]
	d.callsMu.Unlock()
	return c, ok
}

// removeCall drops the Call-ID -> call mapping and the call's INVITE gates.
func (d *Diago) removeCall(callID string) {
	d.callsMu.Lock()
	delete(d.calls, callID)
	d.callsMu.Unlock()
	d.inviteFinalsMu.Lock()
	delete(d.inviteFinals, callID)
	d.inviteFinalsMu.Unlock()
}

// resolveInboundCall returns the call that owns an inbound message with the
// given Call-ID, falling back to currentCall when the Call-ID is not registered
// (initial inbound message, or the 1:1 functional path).
func (d *Diago) resolveInboundCall(callID string) *call {
	if c, ok := d.callByID(callID); ok {
		return c
	}
	return d.current()
}

// current returns currentCall for a sipgo goroutine (transport read,
// request handler). Read under callsMu: tests replace currentCall while
// those goroutines run.
func (d *Diago) current() *call {
	d.callsMu.Lock()
	defer d.callsMu.Unlock()
	return d.currentCall
}

// SetTargetResolver sets a function the runner uses to resolve participant
// names to SIP addresses (e.g., "UAS" -> "127.0.0.1:5061").
func (d *Diago) SetTargetResolver(resolver func(string) string) {
	d.resolveTargetFn = resolver
}

// SetHostOverrides maps SIP hostnames to IPs so that in-dialog requests
// (ACK, BYE, etc.) bypass DNS resolution for known hosts.
func (d *Diago) SetHostOverrides(overrides map[string]string) {
	d.hostOverrides = overrides
}

// Stop shuts down the SIP endpoint and cleans up media resources.
func (d *Diago) Stop() error {
	// Per-call teardown state under the call lock (a late inbound ACK/BYE may
	// still touch these under currentCall.mu concurrently with Stop).
	d.currentCall.mu.Lock()
	// Drain inviteAckRouting so the endpoint does not retain
	// references to dialog states for ACKs that will never arrive
	// (transport failure, test timeout, peer never sends ACK). This
	// keeps the map bounded across endpoint lifetimes.
	d.currentCall.inviteAckRouting = nil
	d.currentCall.mu.Unlock()

	// Endpoint-shared teardown handles under d.mu.
	d.mu.Lock()
	cnDone := d.cnDone
	cancelFn := d.cancel
	d.mu.Unlock()

	// Cancel the endpoint context BEFORE closing the RTP session so
	// background goroutines (the CN generator, ListenAndServe) unblock and stop writing into resources we're
	// about to tear down. The CN goroutine selects on ctx.Done; on
	// cancel it returns and closes cnDone, after which it's safe to
	// close the underlying RTP session.
	if cancelFn != nil {
		cancelFn()
	}
	// A hold holds sendMu while it sends, and the CN goroutine may be
	// waiting for it: end the hold before waiting for that goroutine.
	d.currentCall.closeHolds()
	if cnDone != nil {
		<-cnDone
	}

	d.currentCall.closeMedia()
	if d.server != nil {
		_ = d.server.Close()
	}
	if d.client != nil {
		_ = d.client.Close()
	}
	// Close the UserAgent: it owns the transport layer and every accepted
	// connection. sipgo's Server.Close() is a no-op and cancelling the
	// server context closes only the listener, so a peer pooling TCP
	// connections (OpenSIPS, tcp_connection_lifetime) would reuse a dead
	// one for the next scenario, which then times out like a lost INVITE.
	//
	// Each teardown logs one expected `WARN TCP ref went negative ...
	// ref=-1`, not a leak: the cancel above TryClose()s the connections,
	// ua.Close() closes them, and sipgo's ref<0 branch
	// (sip/transport_tcp.go) only warns, closing the socket once.
	if d.ua != nil {
		_ = d.ua.Close()
	}
	// Wait for the serve goroutine to close the listener's socket.
	// Callers (especially integration tests that immediately rebind the
	// same port range) must synchronize on "socket truly released" —
	// without this, the next Diago.Start can hit EADDRINUSE.
	if d.listenDone != nil {
		<-d.listenDone
	}
	return nil
}

// captureLastReceived extracts all headers and body from a received SIP
// message for assertion evaluation, attributing them to the call that owns the
// message's Call-ID (currentCall fallback in the 1:1 functional path).
func (d *Diago) captureLastReceived(req *sip.Request, res *sip.Response) {
	var callID string
	if res != nil {
		callID = msgCallID(res)
	}
	if req != nil {
		callID = msgCallID(req)
	}
	d.captureLastReceivedOn(d.resolveInboundCall(callID), callID, req, res)
}

// captureLastReceivedOn stores the message's headers/body on c and (re)registers
// callID to it. Callers on a path where the owning call is already known — a
// late CANCEL observed via a stale INVITE transaction after the call was removed
// from the registry — must pass it explicitly, so resolveInboundCall's
// currentCall fallback cannot store the headers on, and re-bind the stale
// Call-ID to, whatever scenario is now current.
func (d *Diago) captureLastReceivedOn(c *call, callID string, req *sip.Request, res *sip.Response) {
	hdrs, body := headersAndBody(req, res)
	c.mu.Lock()
	c.lastHeaders = hdrs
	c.lastBody = body
	if req != nil {
		c.lastReceivedReq = requestCopyOf(req)
		c.lastReceivedURI = req.Recipient.String()
		c.lastReceivedSource = req.Source()
	}
	if res != nil {
		c.lastReceivedSource = res.Source()
		c.lastReceivedReason = res.Reason
		c.lastReceivedResp = responseKeyOf(res)
	}
	c.mu.Unlock()
	d.registerCall(callID, c)
}

// transportOf is the TLS state of the connection with c's last message's
// peer: one this endpoint accepted, else the one it dialed.
func (d *Diago) transportOf(c *call, sent bool) TransportContext {
	c.mu.Lock()
	peer := c.lastReceivedSource
	if sent {
		peer = c.lastSentDest
	}
	c.mu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if st, ok := d.acceptedTLS[peer]; ok {
		return TransportContext{TLS: cloneTLSStatePtr(st)}
	}
	return TransportContext{TLS: cloneTLSStatePtr(d.lastSentTLSState)}
}

// cloneTLSStatePtr returns a pointer to a shallow copy of the TLS state, or
// nil if the input is nil. This decouples the outer ConnectionState struct
// from the stored field so callers can iterate or mutate top-level fields
// without affecting subsequent reads.
func cloneTLSStatePtr(s *tls.ConnectionState) *tls.ConnectionState {
	if s == nil {
		return nil
	}
	cp := *s
	return &cp
}

// captureLastSent keeps a sent SIP message as an original a copy may repeat
// and as the last sent, for assertion evaluation.
func (d *Diago) captureLastSent(c *call, req *sip.Request, res *sip.Response) {
	d.captureLastSentAt(c, req, res, time.Time{})
}

// captureLastSentAt is captureLastSent for a message on the wire since at,
// before its step: sipgo's ACK to a non-2xx.
func (d *Diago) captureLastSentAt(c *call, req *sip.Request, res *sip.Response, at time.Time) {
	if d.countCopies.Load() {
		var msg sip.Message = res
		if req != nil {
			msg = req
		}
		c.mu.Lock()
		c.sent = append(c.sent, &sentMsg{msg: msg, step: -1, at: at})
		c.mu.Unlock()
	}
	d.setLastSent(c, req, res, true)
}

// setLastSent keeps the message as the call's last sent one, for a step's
// assertions, and with latch its SDP as the call's local description: a
// copy's is already latched.
func (d *Diago) setLastSent(c *call, req *sip.Request, res *sip.Response, latch bool) {
	hdrs, body := headersAndBody(req, res)
	c.mu.Lock()
	c.lastSentHeaders = hdrs
	c.lastSentBody = body
	if req != nil {
		c.lastSentReq = requestCopyOf(req)
		c.lastSentURI = req.Recipient.String()
		c.lastSentDest = req.Destination()
	}
	if res != nil {
		c.lastSentDest = res.Destination()
		c.lastSentReason = res.Reason
		c.lastSentResp = responseKeyOf(res)
	}
	// Sticky LOCAL SDP: latch when the sent body carries an SDP payload.
	// RFC 4566 §5: SDP MUST begin with `v=0` on its own line — a body
	// starting with that prefix is treated as SDP. Non-SDP sends
	// (ACK with no body, in-dialog REFER, etc.) leave the field
	// unchanged so downstream inspection (e.g. rtcp_mux_negotiated)
	// keeps seeing the actual O/A body.
	ct, _ := assertpkg.HeaderValue(hdrs, "Content-Type")
	if part := sdpFromBody(ct, body); latch && len(part) > 0 {
		owner := inboundReq{}
		if req != nil && req.Method == sip.INVITE {
			owner = sentOfferKey(req)
			if c.sentOffers == nil {
				c.sentOffers = map[inboundReq]sentOffer{}
			}
			c.sentOffers[owner] = sentOffer{before: c.localNegotiatedSDP, beforeOwner: c.localOwner}
		}
		c.localNegotiatedSDP, c.localOwner = part, owner
	}
	c.mu.Unlock()
}
