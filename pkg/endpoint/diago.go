package endpoint

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"log"
	"maps"
	"math/big"
	"net"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/gobwas/ws"
	"github.com/icholy/digest"
	"github.com/pion/rtcp"
	"github.com/pion/srtp/v3"
	"golang.org/x/sync/singleflight"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/capture"
	mediapkg "github.com/46labs/sipmaid/pkg/media"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/sipmime"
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
	// Auto marks a session refresh, its 200 and its ACK, answered without a
	// step (@session.refresh answer). The audit skips it.
	Auto bool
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
// sdpRole is the SDPRole decision made by blockingHandler / handle() at
// receipt time, BEFORE the OfferState transition. matchMsg gates
// RemoteSDP on this value so the apply-body decision honors the PRE-
// transition state (codex v2 BLOCKER 1) without racing the RTP
// MonitorBackground goroutine in the diago-media layer.
// SDPRoleNone means "no role computed" — body application is
// unrestricted (legacy behavior).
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

// Diago is a real SIP endpoint backed by the sipgo library.
// It can send and receive SIP requests and responses.
type Diago struct {
	name string
	cfg  types.Participant

	logHeaders atomic.Bool // LogHeaders
	trackRTP   atomic.Bool // TrackRTP
	refreshes  atomic.Bool // AnswerRefreshes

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

	// currentCall is the call the runner drives (the functional/1:1 handle).
	// Never nil after NewDiago. See call.go. Only tests replace it after
	// Start, under callsMu; sipgo goroutines read it through current().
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

	// observer is notified for every RTP packet read/written, if set
	// (the runner-managed media.Collector slot).
	observer RTPObserver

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
	stirCert         *x509.Certificate // local leaf cert, served via the cert URL for verifiers

	// txObservers buffers INVITE responses keyed by the request's Via
	// branch ID. Set up by sendRequest before TransactionRequest fires,
	// torn down when the outer ctx cancels. Bypasses sipgo's client TX
	// FSM (which silently drops 1xx after the FSM transitions to
	// Accepted on the first 2xx — RFC 6026 §7.2, see fork test gap).
	txObservers   map[string]chan *sip.Response
	txObserversMu sync.Mutex

	// inviteFinals holds one gate per sent INVITE (see inviteGate).
	// Endpoint-wide: concurrent calls share the endpoint's socket.
	inviteFinals   map[inviteFinalKey]*inviteGate
	inviteFinalsMu sync.Mutex

	cancel context.CancelFunc
	// ctx is the cancellable context derived from Start's caller; used
	// by background goroutines (CN generator, etc.) so they unblock
	// the moment Stop() runs without each goroutine needing its own
	// shutdown channel.
	ctx context.Context

	// countCopies enables arrival counting (see CountCopies).
	countCopies atomic.Bool
	// listenDone is closed by the ListenAndServe goroutine when it
	// returns (i.e., after the underlying UDP/TCP/TLS socket is fully
	// closed). Stop() waits on it so callers (especially integration
	// tests recycling bind ports back-to-back) can synchronize on
	// "this endpoint has truly released its port" rather than just
	// "Stop has been called."
	listenDone chan struct{}

	// cnDone is closed by the CN goroutine when it returns; Stop()
	// waits on it before closing the RTP session so no CN write fires
	// against a closed pion writer. Nil when SendCN is disabled.
	cnDone chan struct{}
}

// observeMessage is registered on the TransportLayer; it sees every
// inbound message synchronously in the UDP read goroutine, before
// sipgo's TransactionLayer spawns its per-response goroutine. We use
// this to receive INVITE responses in strict wire order regardless of
// the client-TX FSM state (which would otherwise drop 1xx after 2xx).
//
// Keyed by the request's Via branch ID (which sendRequest stamped
// before calling TransactionRequest). Sends are non-blocking — the
// per-tx channel is buffered, but if a runaway scenario fills it we
// log and drop. Sends to an unregistered branch are ignored: any
// response not from a tx we created is irrelevant.
func (d *Diago) observeMessage(msg sip.Message) {
	if req, ok := msg.(*sip.Request); ok {
		d.countArrival(req)
		return
	}
	res, ok := msg.(*sip.Response)
	if !ok {
		return
	}
	// Skip CANCEL responses. CANCEL reuses the INVITE's top Via branch
	// per RFC 3261 §17.1.1.3, so a CSeq-blind route-by-branch would
	// mis-deliver the 200 OK to CANCEL into the INVITE observer — the
	// INVITE response handler would then run captureDialogState and
	// fire EventAnswered on a dialog that's actually being torn down,
	// transitioning to PhaseAnswering / PhaseAnswered. Filter on CSeq
	// method so CANCEL responses flow through sipgo's own tx.Responses()
	// instead, where sendCancel already drains them. All other request
	// methods (INVITE, BYE, re-INVITE, INFO, …) use their own distinct
	// Via branches and don't have this conflict.
	if cseq := res.CSeq(); cseq != nil && cseq.MethodName == sip.CANCEL {
		return
	}
	via := res.Via()
	if via == nil {
		return
	}
	branchID, _ := via.Params.Get("branch")
	if branchID == "" {
		return
	}
	d.txObserversMu.Lock()
	ch := d.txObservers[branchID]
	d.txObserversMu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- res:
	default:
		log.Printf("diago %q: response observer channel full for branch %s; dropping status %d", d.name, branchID, res.StatusCode)
	}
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

// AwaitRetransmits waits for the current call's @retransmit copies to be
// written and returns the first write error.
func (d *Diago) AwaitRetransmits() error { return d.currentCall.awaitRetransmits() }

// CountCopies turns on arrival counting for RequestCopies. Off by default:
// it costs a lock per inbound request on the transport read goroutine.
func (d *Diago) CountCopies() { d.countCopies.Store(true) }

// RequestCopies reports how many times the request reached this endpoint's
// transport on the current call.
func (d *Diago) RequestCopies(key RequestCopy) int {
	return d.currentCall.requestCopies(key)
}

// CommittedCodecs returns the current call's committed negotiated codecs.
func (d *Diago) CommittedCodecs() []mediapkg.CodecPT { return d.currentCall.committedCodecs() }

func (d *Diago) RTCPOnRTPPort() int64 { return d.currentCall.rtcpOnRTPPort() }

func (d *Diago) SRTPCounts() mediapkg.SRTPCounts { return d.currentCall.srtpCounts() }

func (d *Diago) TakeContinuity() (mediapkg.ContinuityWindow, bool) {
	return d.currentCall.takeContinuity()
}

func (d *Diago) SSRCSources() ([]mediapkg.SSRCCount, bool) { return d.currentCall.ssrcSources() }

// TrackRTP runs calls on sipmaid's transport, tracking the RTP they receive
// for rtp_continuous. Set before Start.
func (d *Diago) TrackRTP(on bool) { d.trackRTP.Store(on) }

// LastRequestURI returns the Request-URI of the last request this endpoint
// sent (sent=true) or received on the current call.
func (d *Diago) LastRequestURI(sent bool) string { return d.currentCall.lastRequestURI(sent) }

// LastRequestCopy returns the identity of the last request this endpoint
// sent (sent=true) or received on the current call.
func (d *Diago) LastRequestCopy(sent bool) RequestCopy {
	return d.currentCall.lastRequestCopy(sent)
}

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

func (d *Diago) isWebSocket() bool {
	return isWebSocketTransport(strings.ToLower(d.cfg.Transport))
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
	for _, g := range d.inviteFinals {
		if g.observed && !g.isOpen() {
			return g
		}
	}
	return nil
}

// takeInviteGate removes the gate for key and waits for it to open. nil
// means no INVITE was sent under that key.
func (d *Diago) takeInviteGate(ctx context.Context, key inviteFinalKey) (*inviteGate, error) {
	d.inviteFinalsMu.Lock()
	gate := d.inviteFinals[key]
	delete(d.inviteFinals, key)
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
}

// stirFreshness bounds how old a PASSporT iat claim may be before
// verifyIdentityHeader rejects it. RFC 8224 §5.4 leaves the value to
// implementation policy; 60s matches common STIR/SHAKEN deployments
// and ATIS-1000074 §6 "freshness" guidance. A future round may make
// this Participant-configurable; for now it is a package constant.
const stirFreshness = 60 * time.Second

// loadSTIRConfig populates the STIR/SHAKEN-related fields on Diago from
// the participant configuration. Each block (sign config, verify config)
// is independent — an endpoint can sign only, verify only, both, or
// neither. PEM files are read once at Start time; certs and keys are
// then in memory for the endpoint lifetime.
func (d *Diago) loadSTIRConfig(cfg types.Participant) error {
	// Sign side: cert + private key + cert URL all required together.
	signFieldsSet := cfg.STIRCertFile != "" || cfg.STIRKeyFile != "" || cfg.STIRCertURL != ""
	if signFieldsSet {
		if cfg.STIRCertFile == "" || cfg.STIRKeyFile == "" || cfg.STIRCertURL == "" {
			return errors.New("stir_cert, stir_key, and stir_cert_url must all be set together")
		}
		certPEM, err := os.ReadFile(cfg.STIRCertFile)
		if err != nil {
			return fmt.Errorf("read stir_cert %q: %w", cfg.STIRCertFile, err)
		}
		block, _ := pem.Decode(certPEM)
		if block == nil || block.Type != "CERTIFICATE" {
			return fmt.Errorf("stir_cert %q: expected PEM CERTIFICATE", cfg.STIRCertFile)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return fmt.Errorf("stir_cert %q: parse: %w", cfg.STIRCertFile, err)
		}
		d.stirCert = cert

		keyPEM, err := os.ReadFile(cfg.STIRKeyFile)
		if err != nil {
			return fmt.Errorf("read stir_key %q: %w", cfg.STIRKeyFile, err)
		}
		keyBlock, _ := pem.Decode(keyPEM)
		if keyBlock == nil {
			return fmt.Errorf("stir_key %q: expected PEM block", cfg.STIRKeyFile)
		}
		// Accept both PKCS#8 and SEC 1 EC private key encodings.
		var ecKey *ecdsa.PrivateKey
		switch keyBlock.Type {
		case "EC PRIVATE KEY":
			ecKey, err = x509.ParseECPrivateKey(keyBlock.Bytes)
		case "PRIVATE KEY":
			generic, perr := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
			if perr != nil {
				err = perr
				break
			}
			var ok bool
			ecKey, ok = generic.(*ecdsa.PrivateKey)
			if !ok {
				return fmt.Errorf("stir_key %q: not an ECDSA key (got %T)", cfg.STIRKeyFile, generic)
			}
		default:
			return fmt.Errorf("stir_key %q: unexpected PEM type %q", cfg.STIRKeyFile, keyBlock.Type)
		}
		if err != nil {
			return fmt.Errorf("stir_key %q: parse: %w", cfg.STIRKeyFile, err)
		}
		d.stirSignKey = ecKey
		d.stirCertURL = cfg.STIRCertURL
		d.stirAttest = cfg.STIRAttest
	}

	// Verify side: trust anchors file is the only required field.
	if cfg.STIRTrustAnchorsFile != "" {
		bundle, err := os.ReadFile(cfg.STIRTrustAnchorsFile)
		if err != nil {
			return fmt.Errorf("read stir_trust_anchors %q: %w", cfg.STIRTrustAnchorsFile, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(bundle) {
			return fmt.Errorf("stir_trust_anchors %q: no certs found", cfg.STIRTrustAnchorsFile)
		}
		d.stirTrustAnchors = pool
	}
	return nil
}

// signIdentityHeader produces a complete RFC 8224 Identity header value
// for an outgoing INVITE. destTNs accepts the array shape RFC 8225
// §5.2.2 mandates; for a single callee, pass a one-element slice. Both
// orig and dest values must be valid E.164 numbers — sipmaid's STIR
// policy refuses to sign non-E.164 claims because verifiers (including
// our own bindPASSporTToRequest) would reject them.
func (d *Diago) signIdentityHeader(origTN string, destTNs []string) (string, error) {
	if d.stirSignKey == nil {
		return "", errors.New("STIR signing not configured")
	}
	if !isE164(origTN) {
		return "", fmt.Errorf("STIR sign: orig TN %q is not a valid E.164 number", origTN)
	}
	if len(destTNs) == 0 {
		return "", errors.New("STIR sign: no destination TNs supplied")
	}
	for _, d := range destTNs {
		if !isE164(d) {
			return "", fmt.Errorf("STIR sign: dest TN %q is not a valid E.164 number", d)
		}
	}
	claims := stirshaken.PASSporT{
		Orig:   stirshaken.OrigIdentity{TN: origTN},
		Dest:   stirshaken.DestIdentity{TN: destTNs},
		Attest: d.stirAttest,
	}
	token, err := stirshaken.Sign(claims, d.stirSignKey, d.stirCertURL)
	if err != nil {
		return "", err
	}
	hdr := stirshaken.IdentityHeader{Token: token, Info: d.stirCertURL, Alg: "ES256"}
	if d.stirAttest != "" {
		hdr.Ppt = "shaken"
	}
	return stirshaken.EncodeIdentityHeader(hdr)
}

// verifyIdentityHeader parses and verifies an Identity header from an
// incoming INVITE. Stores the result in d.currentCall.lastReceivedSTIR; non-fatal
// errors are returned as a STIRResult with Verified=false and Error set
// so tests can assert on either success or specific failure modes.
//
// The req argument is required for RFC 8224 §6.4.1 binding: after the
// signature + cert chain pass, the verifier MUST confirm the PASSporT's
// orig.tn / dest.tn claims match the SIP message's From / To identity.
// Otherwise an attacker could replay a valid Identity header onto a
// different call and still be marked verified.
func (d *Diago) verifyIdentityHeader(c *call, req *sip.Request, rawHeader string) {
	if d.stirTrustAnchors == nil {
		return // verification disabled
	}
	result := &types.STIRResult{}

	finalize := func() {
		c.mu.Lock()
		c.lastReceivedSTIR = result
		c.mu.Unlock()
	}

	parsed, err := stirshaken.DecodeIdentityHeader(rawHeader)
	if err != nil {
		result.Error = fmt.Errorf("decode: %w", err)
		finalize()
		return
	}
	// Cross-check the SIP-header parameters against the JWT protected
	// header. RFC 8224 §5 expects the verifier to honor both layers;
	// silently trusting the JWT header's x5u/alg over the SIP-level
	// info=/alg= lets a malicious sender publish one URL on the wire
	// while pointing the JWT at a different cert.
	jwtHdr, err := stirshaken.ParseJWTHeader(parsed.Token)
	if err != nil {
		result.Error = fmt.Errorf("decode JWT header: %w", err)
		finalize()
		return
	}
	if jwtHdr.X5U == "" {
		result.Error = errors.New("JWT header missing x5u")
		finalize()
		return
	}
	if jwtHdr.X5U != parsed.Info {
		result.Error = fmt.Errorf("identity info=%q does not match JWT x5u=%q", parsed.Info, jwtHdr.X5U)
		finalize()
		return
	}
	if parsed.Alg != "" && jwtHdr.Alg != "" && parsed.Alg != jwtHdr.Alg {
		result.Error = fmt.Errorf("identity alg=%q does not match JWT alg=%q", parsed.Alg, jwtHdr.Alg)
		finalize()
		return
	}
	// RFC 8224 §4.1 / ATIS-1000074: the SHAKEN PASSporT extension
	// requires both layers to advertise it consistently. If the JWT
	// claims ppt="shaken", the SIP Identity header MUST also carry
	// ppt=shaken; conversely an Identity header advertising a ppt
	// extension that the JWT does not honor is also a mismatch.
	if parsed.Ppt != jwtHdr.Ppt {
		result.Error = fmt.Errorf("identity ppt=%q does not match JWT ppt=%q", parsed.Ppt, jwtHdr.Ppt)
		finalize()
		return
	}
	if jwtHdr.Typ != "" && jwtHdr.Typ != "passport" {
		result.Error = fmt.Errorf("JWT typ=%q not %q (RFC 8225 §6)", jwtHdr.Typ, "passport")
		finalize()
		return
	}
	// Cert fetch: default to HTTPFetchCert for any x5u. When the local
	// endpoint also publishes a signing cert, we additionally serve
	// our own cert from memory for our own URL — that avoids needing
	// an HTTPS server in hermetic tests where signer and verifier are
	// co-resident, AND it does not poison the bidirectional case
	// (signer A and signer B exchanging INVITEs each verified by the
	// other): when the incoming x5u does not match our local URL, the
	// fetcher MUST fall through to HTTPFetchCert instead of failing.
	fetcher := stirshaken.HTTPFetchCert
	if d.stirCert != nil {
		fetcher = func(url string) (*x509.Certificate, error) {
			if url == d.stirCertURL {
				return d.stirCert, nil
			}
			return stirshaken.HTTPFetchCert(url)
		}
	}
	passport, err := stirshaken.Verify(parsed.Token, d.stirTrustAnchors, fetcher)
	if err != nil {
		result.Error = err
		finalize()
		return
	}

	// PASSporT-to-SIP binding (RFC 8224 §6.4.1). Stage these into the
	// result first so callers can see what the PASSporT claimed even
	// when downstream checks reject the call.
	result.Attest = passport.Attest
	result.Origid = passport.Origid
	result.OrigTN = passport.Orig.TN
	result.DestTNs = passport.Dest.TN

	// Freshness check (RFC 8224 §5.4 — verifiers SHOULD reject stale
	// PASSporTs to limit replay attack surface). Sixty seconds is the
	// commonly-cited industry default; ATIS-1000074 does not mandate a
	// specific value but expects "freshness."
	if err := stirshaken.ValidateFreshness(passport, stirFreshness); err != nil {
		result.Error = fmt.Errorf("freshness: %w", err)
		finalize()
		return
	}

	if err := bindPASSporTToRequest(passport, req); err != nil {
		result.Error = err
		finalize()
		return
	}

	result.Verified = true
	finalize()
}

// bindPASSporTToRequest enforces RFC 8224 §6.4.1 under sipmaid's strict
// E.164 exact-match policy: the PASSporT's orig.tn MUST be a valid E.164
// number equal to the INVITE's From-user (also a valid E.164), and the
// PASSporT's dest.tn array MUST contain a valid E.164 entry equal to
// the INVITE's To-user. Any non-E.164 value — on either the PASSporT
// or the SIP message — is rejected outright; this is intentionally
// stricter than RFC 8225 (which permits URI-only claims) because the
// policy is "TN-based STIR/SHAKEN, no soft passes." URI-only callers
// can be added in a future round.
func bindPASSporTToRequest(p *stirshaken.PASSporT, req *sip.Request) error {
	from := req.From()
	if from == nil {
		return errors.New("identity binding: INVITE has no From header")
	}
	to := req.To()
	if to == nil {
		return errors.New("identity binding: INVITE has no To header")
	}

	wantOrig := stirTN(from.Address.User)
	if !isE164(wantOrig) {
		return fmt.Errorf("identity binding: From user %q is not a valid E.164 number", from.Address.User)
	}
	if !isE164(p.Orig.TN) {
		return fmt.Errorf("identity binding: orig.tn=%q is not a valid E.164 number", p.Orig.TN)
	}
	if p.Orig.TN != wantOrig {
		return fmt.Errorf("identity binding: orig.tn=%q does not match From user %q", p.Orig.TN, wantOrig)
	}

	wantDest := stirTN(to.Address.User)
	if !isE164(wantDest) {
		return fmt.Errorf("identity binding: To user %q is not a valid E.164 number", to.Address.User)
	}
	if len(p.Dest.TN) == 0 {
		return errors.New("identity binding: PASSporT dest.tn is empty")
	}
	for _, d := range p.Dest.TN {
		if !isE164(d) {
			return fmt.Errorf("identity binding: dest.tn entry %q is not a valid E.164 number", d)
		}
		if d == wantDest {
			return nil
		}
	}
	return fmt.Errorf("identity binding: dest.tn=%v does not contain To user %q", p.Dest.TN, wantDest)
}

// isE164 returns true if s is a syntactically valid E.164 number:
// a leading "+" followed by 1..15 decimal digits, with no other
// characters allowed. ITU-T E.164 §1.1 caps the length at 15 digits.
func isE164(s string) bool {
	if len(s) < 2 || len(s) > 16 || s[0] != '+' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// stirTN normalizes a SIP user portion into an E.164-style "tn" claim
// value. If the value already starts with "+" it is left alone; if it
// is otherwise all digits it gets a leading "+". Non-numeric users
// (e.g. "alice") pass through verbatim — RFC 8225 §5.2.1 allows any
// string in the "tn" claim and verifiers compare it to From/To.
func stirTN(user string) string {
	if user == "" {
		return ""
	}
	if user[0] == '+' {
		return user
	}
	allDigits := true
	for _, r := range user {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return "+" + user
	}
	return user
}

// LastReceivedSTIR returns the most recent Identity-header verification
// result, or nil if no verification has run on this endpoint.
func (d *Diago) LastReceivedSTIR() *types.STIRResult {
	d.currentCall.mu.Lock()
	defer d.currentCall.mu.Unlock()
	if d.currentCall.lastReceivedSTIR == nil {
		return nil
	}
	cp := *d.currentCall.lastReceivedSTIR
	return &cp
}

// NewDiago creates a new Diago endpoint with the given name.
func NewDiago(name string) *Diago {
	return &Diago{
		name:         name,
		txObservers:  make(map[string]chan *sip.Response),
		inviteFinals: make(map[inviteFinalKey]*inviteGate),
		currentCall:  newCall(),
		calls:        make(map[string]*call),
	}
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
	for key := range d.inviteFinals {
		if key.callID == callID {
			delete(d.inviteFinals, key)
		}
	}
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

// msgCallID returns the Call-ID of a SIP request or response, or "".
func msgCallID(m interface{ CallID() *sip.CallIDHeader }) string {
	if c := m.CallID(); c != nil {
		return c.Value()
	}
	return ""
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

func (d *Diago) RtpReader() *media.RTPPacketReader { return d.currentCall.media.load().reader }

func (d *Diago) RtpWriter() *media.RTPPacketWriter { return d.currentCall.media.load().writer }

// Name returns the endpoint name.
func (d *Diago) Name() string {
	return d.name
}

// Start initializes the SIP endpoint: creates UserAgent, Client, Server,
// registers SIP request handlers, and starts listening.
func (d *Diago) Start(ctx context.Context, cfg types.Participant) error {
	// Resolve carrier-profile-driven defaults onto explicit fields so
	// downstream code reads ONE consistent source of truth and never
	// has to re-check CarrierProfile (cluster 2 v9 M5).
	cfg.ApplyCarrierProfile()
	d.cfg = cfg
	d.currentCall.pendingTx = make(map[string][]pendingTransaction)
	// A fresh owner: a Stop before this Start ended the last one, and one a
	// pre-Start SetCapture ran ends here rather than leaking.
	d.currentCall.media.stop(func() {})
	d.currentCall.media = &mediaOwner{}
	d.currentCall.pendingInvites = make(map[*dialog.State][]*sip.Request)
	d.currentCall.inviteAckRouting = make(map[inviteAckKey]*dialog.State)
	d.currentCall.dialogs = dialog.NewManager()
	d.currentCall.dialogs.Set("default") // Call-ID and CSeq=1 set by dialog.NewState.

	if err := d.loadSTIRConfig(cfg); err != nil {
		return fmt.Errorf("diago %q: STIR config: %w", d.name, err)
	}

	host, portStr, err := net.SplitHostPort(cfg.Bind)
	if err != nil {
		return fmt.Errorf("diago %q: invalid bind address %q: %w", d.name, cfg.Bind, err)
	}
	portInt, err := strconv.Atoi(portStr)
	if err != nil {
		return fmt.Errorf("diago %q: invalid port %q: %w", d.name, portStr, err)
	}
	// Range-check here: an out-of-range port reaches ListenAndServe, whose
	// failure surfaces five seconds later as "timeout waiting for server to
	// start" and says nothing about the port.
	if portInt < 0 || portInt > 65535 {
		return fmt.Errorf("diago %q: bind port %d out of range", d.name, portInt)
	}

	// Resolve the advertised addresses once. An endpoint behind 1:1 NAT (an
	// EC2 Elastic IP) cannot bind its public address, so what it binds and
	// what it must put on the wire are different addresses; with no
	// advertise_* attributes both collapse to the bind address.
	if err := d.resolveAdvertised(cfg, host, portInt); err != nil {
		return err
	}

	// Create MediaSession for RTP/RTCP with OS-allocated port.
	//
	// Assigned via a local, NOT straight into the field: diago returns a
	// non-nil half-built session alongside its error, and its Close() then
	// dereferences the socket it never opened. Stop() guards on `mediaSess !=
	// nil`, so storing the failed value turns a bind error into a panic — and
	// a bind error is a routine outcome here, not a corner case (two overlapping
	// hostNetwork runs collide on the fixed node ports by design).
	// An empty bind host (":5060") means the wildcard, the same as
	// "0.0.0.0:5060" — but net.ParseIP("") is nil and diago rejects a nil
	// local address, so the two spellings of one intent behaved differently.
	d.mediaIP = bindMediaIP(host)
	var ms *media.MediaSession
	if strings.EqualFold(cfg.Media, "webrtc") {
		// Browser-style media: ICE over one UDP socket, DTLS-SRTP keyed by
		// diago, RTP and RTCP multiplexed. The MediaSession rides the ICE
		// transport's conns instead of sockets of its own.
		mediaSess, leg, err := d.newWebRTCMediaSession(d.mediaIP, d.advMediaIP)
		if err != nil {
			return fmt.Errorf("diago %q: create webrtc media session: %w", d.name, err)
		}
		ms = mediaSess
		d.currentCall.webrtc = leg
	} else {
		mediaSess, mux, err := d.newPlainMediaSession()
		if err != nil {
			return fmt.Errorf("diago %q: create media session: %w", d.name, err)
		}
		d.currentCall.wire = mux
		// The socket bound the bind IP above; the SDP must carry the advertised
		// one. ExternalIP drives the c= line (diago media_session.go); the o=
		// line is rewritten in advertiseSDPOrigin on the way out.
		mediaSess.ExternalIP = d.advMediaIP
		ms = mediaSess
	}

	// codec= narrows the offer; the default list stays diago's.
	if codecs, cerr := codecsFor(cfg.Codec); cerr != nil {
		// Not published yet, so Stop cannot reach it.
		_ = ms.Close()
		return fmt.Errorf("diago %q: %w", d.name, cerr)
	} else if codecs != nil {
		ms.Codecs = codecs
	}

	// Configure SDES-SRTP if requested.
	if cfg.SRTP == "sdes" {
		ms.SecureRTP = 1
		ms.SRTPAlg = srtpAlgFromString(d.sdesSuite())
	}
	d.currentCall.setMediaSession(ms)

	// Determine transport early (needed for TLS config on UA).
	transport := strings.ToLower(cfg.Transport)
	if transport == "" {
		transport = "udp"
	}

	// Create UserAgent
	uaOpts := []sipgo.UserAgentOption{sipgo.WithUserAgentHostname(d.advHost)}
	if isSecureTransport(transport) {
		// Outbound config — used by the SIP client when this endpoint dials
		// a remote TLS peer. Its VerifyConnection writes to lastSentTLSState
		// because, semantically, this is the handshake "we sent" the
		// connection toward.
		//
		// Mutual TLS (client presenting a cert to the server) is not in
		// scope for current sipmaid scenarios — outboundCfg.Certificates is
		// intentionally empty. Add it here if a future scenario needs mTLS.
		outboundCfg := &tls.Config{}
		if cfg.TLSInsecure {
			outboundCfg.InsecureSkipVerify = true
		}
		if cfg.TLSServerName != "" {
			outboundCfg.ServerName = cfg.TLSServerName
		}
		outboundCfg.VerifyConnection = func(state tls.ConnectionState) error {
			cp := state
			d.mu.Lock()
			d.lastSentTLSState = &cp
			d.mu.Unlock()
			return nil
		}

		// Every TLS endpoint accepts too: a UAC's bind port receives
		// in-dialog requests.
		cert, err := generateSelfSignedCert(d.advHost)
		if err != nil {
			return fmt.Errorf("diago %q: generate self-signed cert: %w", d.name, err)
		}
		inboundCfg := &tls.Config{
			Certificates: []tls.Certificate{cert},
			// Ask, not require: @assert.tls.cert_* reads a client's
			// certificate, and a peer without one still connects.
			ClientAuth: tls.RequestClientCert,
		}
		// Each accepted connection records its handshake under the peer
		// address its messages carry as Source.
		d.acceptedTLS = map[string]*tls.ConnectionState{}
		inboundCfg.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			peer := hello.Conn.RemoteAddr().String()
			cfg := inboundCfg.Clone()
			cfg.GetConfigForClient = nil
			cfg.VerifyConnection = func(state tls.ConnectionState) error {
				cp := state
				d.mu.Lock()
				d.acceptedTLS[peer] = &cp
				d.mu.Unlock()
				return nil
			}
			return cfg, nil
		}

		// sipgo dials only when no pooled connection to the address is
		// open, so a dial supersedes any accepted handshake from it.
		dialer := func(laddr net.Addr) net.Dialer {
			return net.Dialer{Timeout: time.Minute, LocalAddr: laddr, ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
				d.mu.Lock()
				delete(d.acceptedTLS, address)
				d.mu.Unlock()
				return nil
			}}
		}
		uaOpts = append(uaOpts,
			sipgo.WithUserAgenTLSConfig(outboundCfg),
			sipgo.WithUserAgentTransportLayerOptions(sip.WithTransportLayerTransports(sip.TransportsConfig{
				TLS: &sip.TransportTLS{TransportTCP: &sip.TransportTCP{DialerCreate: dialer}},
			})))
		d.inboundTLSConfig = inboundCfg
	}
	d.ua, err = newUserAgent(transport, cfg.Origin, uaOpts...)
	if err != nil {
		return fmt.Errorf("diago %q: create UA: %w", d.name, err)
	}
	// Pre-FSM response observer (BLOCKER fix): sipgo's client TX FSM
	// silently drops 1xx that arrive after a 2xx has transitioned the
	// state machine to Accepted (transaction_client_tx_fsm.go:84-113
	// default arm). Forking peers emit multiple early-dialog responses
	// in rapid succession; this observer captures them at the transport
	// layer (before TX matching) and routes them via per-branch channels
	// consumed by sendRequest's response goroutine.
	d.ua.TransportLayer().OnMessage(d.observeMessage)

	// Create Server before Client. ListenAndServe (below) binds the UDP socket
	// and registers it in the transport connection pool. When the Client is
	// created with WithClientConnectionAddr, it finds the existing connection
	// in the pool and reuses it instead of binding a second socket.
	d.server, err = sipgo.NewServer(d.ua)
	if err != nil {
		return fmt.Errorf("diago %q: create server: %w", d.name, err)
	}

	// blockingHandler stores the pending transaction and notifies the
	// incoming channel, then blocks until a final response is sent. This
	// is required because sipgo calls tx.TerminateGracefully() after the
	// handler returns. If we return before a final response (2xx+) is
	// sent, the transaction is terminated immediately.
	blockingHandler := func(req *sip.Request, tx sip.ServerTransaction) {
		done := make(chan struct{})
		method := string(req.Method)

		// Capture the active dialog AT REQUEST RECEIPT so subsequent
		// sendResponse calls fire UAS-side FSM events against the
		// originating dialog — same pattern as Round 8 used for UAC
		// client-tx events. A later SetDialog must not misroute the
		// EventAnswerSent / EventByeOKSent transitions.
		// Resolve the call that owns this inbound request by Call-ID. In the
		// 1:1 functional path this is currentCall; the registry makes it
		// per-call once concurrent calls exist. (An initial INVITE with no
		// registered call server-creates in the benchmark path — added with
		// the shared-endpoint work; here it falls back to currentCall,
		// preserving functional behavior.)
		var c *call
		if oc, ok := d.callByID(msgCallID(req)); ok {
			c = oc
		} else if method == "INVITE" && d.onNewCall != nil && !hasToTag(req) {
			// UAS server mode: an inbound initial INVITE with no registered
			// call server-creates one and runs the responder for it.
			c = d.serverCreateCall(req)
		} else {
			c = d.current()
		}
		c.mu.Lock()
		originDialog := inboundDialog(c.dialogs, req)
		c.mu.Unlock()
		d.captureSIPMessage(captureDirectionInbound, req)

		// Cluster 2 BLOCKER 1 + HIGH 5 (codex v2): SDP role check on
		// originDialog (the correctly-scoped dialog at request-receipt
		// time). Invalid+body → fire EventSdpRoleViolation; Offer/
		// Answer + body → transition OfferState on originDialog. Runs
		// BEFORE method-specific transitions so EventInviteReceived /
		// EventReInviteReceived see the correct OfferState. The
		// returned role is carried on incomingMsg so matchMsg gates
		// RemoteSDP against the PRE-transition state without racing
		// the diago-media MonitorBackground goroutine.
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
		}
		inboundRole := SDPRoleNone
		if !laterOverlap {
			inboundRole = applyInboundSDPRole(originDialog, DirectionInbound, method, 0, sdpFromMessage(req.ContentType(), req.Body()))
			// A body the role table refused (an UPDATE offer while the
			// re-INVITE's is open) is not what the next answer answers.
			if inboundRole != SDPRoleInvalid {
				d.noteInboundSDP(c, originDialog, sdpFromMessage(req.ContentType(), req.Body()))
			}
			// A re-INVITE's offer negotiates on a fork (see exchange).
			if body := sdpFromMessage(req.ContentType(), req.Body()); reinvite && inboundRole == SDPRoleOffer && len(body) > 0 {
				d.openAnswerExchange(c, originDialog, cseqNo(req), dialog.RoleUAS, body)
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
					// RemoteSDP is not transactional in diago v0.28 — it
					// can set Raddr before returning an error — but the
					// error does not reliably mean "unusable": an RTP/SAVP
					// offer returns "no context is created" while the
					// session remains usable once the SRTP context is
					// built, which is how SDES-SRTP calls work today
					// (TestDiagoSDESSRTP arms RTP after exactly this
					// error). The negotiated-state gate below is the part
					// that matters: a body the session refused must not
					// be reported as negotiated.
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
		switch req.Method {
		case sip.INVITE:
			// Codex v3 BLOCKER: reset the per-INVITE O/A completion
			// marker at the START of every new INVITE transaction.
			// A new transaction opens a fresh O/A cycle so the next
			// 200/18x with OfferNone is once again a candidate for
			// delayed-offer 2xx (until the cycle closes again).
			// A re-INVITE overlapping an open one (RFC 3261 §14.2)
			// opens no cycle: the marker still describes the open one.
			phase := originDialog.CurrentPhase()
			if !laterOverlap {
				originDialog.SetInviteOACompleted(false)
			}
			// Distinguish initial INVITE from re-INVITE by the dialog
			// phase at receipt time (cluster 1 FSM expansion):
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
			case phase == dialog.PhaseAnswered || phase == dialog.PhaseHeld || (reinvite && phase == dialog.PhaseUpdating):
				_ = originDialog.EnterUpdate(dialog.EventReInviteReceived, cseqNo(req))
			default:
				// Initial INVITE: clear any prior fork-group routing
				// state on this parent ALIAS before a new fork group
				// forms (idempotent no-op when none exists). Use
				// ActiveName() — the map alias — NOT originDialog.Name,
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
				captureDialogStateFromRequest(originDialog, req)
				transitionOn(originDialog, dialog.EventInviteReceived)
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
			transitionOn(originDialog, dialog.EventByeReceived)
		case sip.REFER:
			// Cluster 3 M2: REFER received on this dialog. Subscription
			// is created on the UAS-side at 2xx send (sendResponse), not
			// here — matches v4 M8 "REFER receive + 2xx send" model so
			// rejected REFERs do not leave dangling subscriptions.
			originDialog.LogEvent(dialog.EventReferReceived)
		case sip.NOTIFY:
			// Cluster 3 M3: NOTIFY received. Log the event and the
			// sipfrag-derived helper.
			originDialog.LogEvent(dialog.EventNotifyReceived)
			if ev := sipfragEventFromBody(req.Body()); ev != "" {
				originDialog.LogEvent(ev)
			}
			// Cluster 3 M7: route to a Subscription via the Event
			// header (RFC 3515 §2.4.6 — Event: refer;id=<refer-cseq>)
			// per RFC 6665 §4.1.3 in-dialog matching. Update state
			// from Subscription-State; update LastNotifyStatus from
			// sipfrag body (NOT transport 2xx — codex v3 HIGH).
			//
			// Mismatched NOTIFYs are LOGGED via EventNotifyReceived
			// above; the canonical 481 response is the test
			// author's job to script (we don't auto-respond — the
			// runner is wire-driven by the scenario).
			routeInboundNotifyToSubscription(originDialog, req)
		case sip.PRACK:
			// Cluster 2 M2: PRACK received on this dialog (RFC 3262).
			originDialog.LogEvent(dialog.EventPrackReceived)
			// HIGH 5 + codex v2 HIGH 4: parse RAck and validate the
			// FULL triplet against the outstanding reliable 1xx per
			// RFC 3262 §7.2. RAck header value is "<rseq> <cseq>
			// <method>"; all three tokens must match what the UAS
			// captured at reliable-1xx send-time. Any field mismatch
			// is a protocol violation; sipmaid logs
			// EventPrackRAckMismatch (the test author scripts the
			// 481 response if testing the error path).
			if rseq, cseq, method, ok := parseRAckHeader(req); ok {
				outRseq, outCseq, outMethod := originDialog.LastSentReliableProvisional()
				if outRseq != 0 && (rseq != outRseq || cseq != outCseq || method != outMethod) {
					originDialog.LogEvent(dialog.EventPrackRAckMismatch)
				}
			}
		case sip.UPDATE:
			// Cluster 2 M3: UPDATE received (RFC 3311). Legal only
			// AFTER first 1xx (early-dialog) OR in established dialog
			// per RFC 3311 §5.1. Pre-first-1xx UPDATE is a protocol
			// violation; we log EventUpdateRejected for observability
			// and the test scenario scripts the 481 response per
			// RFC 3311 §5.1.
			//
			// Established check uses CurrentPhase >= PhaseAnswered
			// because the FSM expansion (cluster 1) puts a confirmed
			// dialog at PhaseAnswered or PhaseHeld/Updating; any of
			// those satisfies the established condition.
			updateAllowed := originDialog.HasFirstProvisional() ||
				phaseAtLeastAnswered(originDialog.CurrentPhase())
			if updateAllowed {
				originDialog.LogEvent(dialog.EventUpdateReceived)
			} else {
				originDialog.LogEvent(dialog.EventUpdateRejected)
			}
		}

		auto := false
		if refreshCheck {
			auto = candidate.refresh(method, inboundRole, len(req.Body()) == 0, sdpFromMessage(req.ContentType(), req.Body()))
			c.offerMu.Unlock()
		}

		// Publish the transaction only now: the FSM events above (re-INVITE
		// ownership above all) must land before a step can respond to it.
		// A refresh answered here is kept from steps and request ordinals.
		pt := pendingTransaction{tx: tx, req: req, done: done, dialog: originDialog, overlap: laterOverlap}
		c.mu.Lock()
		entry := d.inboundLog(req)
		entry.Auto = auto
		c.msgLog = append(c.msgLog, entry)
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
			select {
			case c.pendingTxNotify <- struct{}{}:
			default:
			}
		}

		// For INVITE, register an OnCancel callback so sipmaid can observe
		// CANCEL even though sipgo's transaction layer absorbs it (auto-200
		// to CANCEL, never invokes server.OnCancel for matched-INVITE
		// CANCELs — see sipgo sip/transaction_layer.go handleRequest). Without
		// this hook, tests cannot match `DUT->>UAS: CANCEL` steps because the
		// message never reaches sipmaid's incoming channel.
		//
		// Same shape applies to ACKs to non-2xx responses (e.g., ACK to 487
		// after CANCEL): sipgo's INVITE server tx consumes them at the
		// transaction layer (server_input_ack → inviteStateConfirmed) and
		// does NOT call server.OnAck. The d.server.OnAck handler only fires
		// for in-dialog ACKs to 2xx. Drain tx.Acks() to surface non-2xx
		// ACKs so tests can match them.
		if req.IsInvite() {
			tx.OnCancel(func(cancelReq *sip.Request) {
				// Attribute the CANCEL to the call that owns THIS INVITE (c,
				// captured at receipt), not resolveInboundCall's currentCall
				// fallback. Endpoints are shared across scenarios, so a stale
				// INVITE tx firing late would otherwise log the CANCEL against
				// whatever scenario is now current — a cross-scenario false
				// positive in the audit.
				cancelCall := c
				cancelCall.mu.Lock()
				cancelCall.msgLog = append(cancelCall.msgLog, d.inboundLog(cancelReq))
				cancelCall.cancels = append(cancelCall.cancels, observedCancel{req: cancelReq, dialog: forkParentName(originDialog)})
				cancelCall.mu.Unlock()
				select {
				case cancelCall.pendingTxNotify <- struct{}{}:
				default:
				}
				d.captureLastReceivedOn(cancelCall, msgCallID(cancelReq), cancelReq, nil)
				d.captureSIPMessage(captureDirectionInbound, cancelReq)
				// Fire UAS-side EventCancelReceived at CANCEL receipt
				// — cluster 1 FSM expansion. Previously this fired
				// EventCancelled which sent the dialog directly to
				// terminal; the new transient PhaseCancelling lets
				// the FSM correctly resolve the CANCEL/200 race
				// (RFC 3261 §15.1.2) where a late 2xx may beat the
				// CANCEL.
				transitionOn(originDialog, dialog.EventCancelReceived)
				// The resolved call's incoming is buffered (100). Non-blocking send is the
				// safe choice — blocking here would wedge sipgo's
				// transaction goroutine, breaking subsequent message
				// dispatch. Drop with a log if the buffer is full.
				select {
				case cancelCall.incoming <- incomingMsg{request: cancelReq}:
				default:
					log.Printf("diago %q: dropped CANCEL observation, incoming channel full", d.name)
				}
			})

			// Failure-mode note: if the peer never sends a non-2xx ACK,
			// the blocking INVITE handler waits until ctx is cancelled
			// (test/scenario timeout). That is RFC-correct — the UAS
			// must keep the server tx alive until ACK or timer_h fires —
			// but it changes the user-visible failure mode for malformed
			// scenarios from immediate "handler returned" to
			// timeout-driven failure. Tests should set @timeout
			// generously enough to cover the full ACK round-trip.
			go func() {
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
						ackCall.msgLog = append(ackCall.msgLog, d.inboundLog(ack))
						ackCall.mu.Unlock()
						d.captureLastReceived(ack, nil)
						d.captureSIPMessage(captureDirectionInbound, ack)
						select {
						case d.resolveInboundCall(msgCallID(ack)).incoming <- incomingMsg{request: ack, failureAck: true}:
						default:
							log.Printf("diago %q: dropped ACK observation, incoming channel full", d.name)
						}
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
			}()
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

	// INVITE — no auto-100. The test must explicitly send 100 Trying.
	d.server.OnInvite(blockingHandler)

	// ACK is special: sipgo does not create a server transaction for it
	// (tx is nil), so it does not need blocking. We initialize RTP here
	// immediately so media is ready regardless of whether the test
	// explicitly expects ACK.
	d.server.OnAck(func(req *sip.Request, tx sip.ServerTransaction) {
		d.captureSIPMessage(captureDirectionInbound, req)
		ackCall := d.resolveInboundCall(msgCallID(req))
		ackCall.mu.Lock()
		ackCall.msgLog = append(ackCall.msgLog, d.inboundLog(req))
		// Look up the originDialog for this ACK by (Call-ID, CSeq)
		// — populated at sendResponse 2xx-INVITE time. Pop it out
		// of the map so the same key can't satisfy a future ACK.
		var ackDialog *dialog.State
		var autoAck bool // the ACK to an auto-answered refresh: no step reads it
		if callID := req.CallID(); callID != nil {
			if cseq := req.CSeq(); cseq != nil {
				// The ACK echoes the 2xx's To-tag; include it in the
				// key so a forked ACK routes to the answered branch
				// (B6). Non-forked: this is sipgo's per-call uuid tag.
				ackToTag := ""
				if to := req.To(); to != nil {
					ackToTag, _ = to.Params.Get("tag")
				}
				key := inviteAckKey{callID: callID.Value(), cseq: cseq.SeqNo, localTag: ackToTag}
				ackDialog = ackCall.inviteAckRouting[key]
				delete(ackCall.inviteAckRouting, key)
				// Kept for the call: a repeated ACK is the refresh's too.
				if autoAck = ackCall.autoAcks[key]; autoAck {
					ackCall.msgLog[len(ackCall.msgLog)-1].Auto = true
				}
			}
		}
		ackCall.mu.Unlock()

		// Fire EventAckReceived on the originDialog (cluster 1 FSM
		// expansion). Gated on phase=Answering — the dialog enters
		// Answering on EventAnswerSent and the ACK is what
		// completes it to Answered. If phase is something else
		// (e.g. dialog already moved past, or we never captured a
		// routing because the 2xx went via a different path),
		// transitionOn swallows the invalid transition silently. It
		// fires below, once RTP is armed, so a re-INVITE that waited for
		// the dialog to leave Answering finds media ready.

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
			}
			open, record := d.commitOnAnswer(ackOwner, ackDialog, ackCSeq, dialog.RoleUAS, answer)
			armed := ackOwner.media.load().rtp != nil
			if answer != nil && !open && ackOwner.mediaSession() != nil {
				// No exchange: applied in place before RTP arms, recorded
				// only after. No WebRTC leg starts here (see the spec).
				record = true
				if !armed {
					if err := d.applyRemoteSDP(ackOwner, body, false, false); err != nil {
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
	})
	d.server.OnBye(blockingHandler)
	d.server.OnCancel(blockingHandler)
	d.server.OnOptions(blockingHandler)
	d.server.OnRegister(blockingHandler)
	d.server.OnInfo(blockingHandler)
	d.server.OnMessage(blockingHandler)
	d.server.OnNotify(blockingHandler)
	d.server.OnRefer(blockingHandler)
	d.server.OnSubscribe(blockingHandler)
	d.server.OnUpdate(blockingHandler)
	d.server.OnPrack(blockingHandler) // cluster 2 M2: PRACK request handler

	// Start listening in a goroutine. Use a ready channel to know when the
	// listener is up before returning.
	srvCtx, cancel := context.WithCancel(ctx)
	d.cancel = cancel
	d.ctx = srvCtx
	d.listenDone = make(chan struct{})

	// listenAddr captures the address the listener reported, which is the key
	// sipgo's transport pool registers it under. It is NOT always cfg.Bind: a
	// wildcard bind opens a dual-stack socket whose local address reads
	// "[::]:port", so a pool lookup on the literal "0.0.0.0:port" never
	// matches. Written by the ready callback (sipgo's goroutine), read after
	// listenReady closes.
	listenReady := make(chan struct{})
	var listenAddr atomic.Pointer[string]
	srvCtx = context.WithValue(srvCtx, sipgo.ListenReadyCtxKey, //nolint:staticcheck // sipgo defines key as string
		sipgo.ListenReadyFuncCtxValue(func(network string, addr string) {
			select {
			case <-listenReady:
			default:
				listenAddr.Store(&addr)
				close(listenReady)
			}
		}),
	)

	// Every endpoint listens, whichever role it plays: in SIP a "UAC" still
	// receives in-dialog requests (BYE, re-INVITE) on its bind port.
	go d.serve(srvCtx, transport, cfg.Bind)

	// Wait for the server to be ready or the context to be cancelled.
	select {
	case <-listenReady:
	case <-time.After(5 * time.Second):
		cancel()
		return fmt.Errorf("diago %q: timeout waiting for server to start", d.name)
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	}

	// sipgo race: listenReadyCtx fires AFTER net.ListenUDP succeeds
	// but BEFORE srv.tp.ServeUDP() calls pool.Add() (sipgo
	// server.go:129 + transport_udp.go:61). If the client (created
	// below) opens TransactionRequest before pool.Add() runs,
	// sipgo's createConnection misses the pool and ListenPackets on
	// the same laddr → kernel EADDRINUSE. Wait deterministically by
	// polling TransportLayer().GetConnection until the listener
	// appears in the pool; yield the scheduler between attempts so
	// the ServeUDP goroutine gets to run.
	poolAddr := cfg.Bind
	if a := listenAddr.Load(); a != nil && *a != "" {
		poolAddr = *a
	}

	// An ephemeral bind ("host:0", which run.go defaults benchmark endpoints
	// to) leaves advPort at 0, and sipgo omits a zero port when it serializes
	// a URI or Via (uri.go:85, headers.go:932). The peer then reads the
	// absent port as 5060 and addresses its responses and in-dialog requests
	// there. Adopt the port the listener actually got. Only when no port is
	// known yet: an explicit advertise_sip port, or a fixed bind port, is
	// already in advPort and must win.
	if d.advPort == 0 {
		if _, portStr, perr := net.SplitHostPort(poolAddr); perr == nil {
			if port, cerr := strconv.Atoi(portStr); cerr == nil {
				d.advPort = port
			}
		}
	}
	// Only the UDP and TCP listeners register themselves in the pool. The TLS
	// and WebSocket transports add entries on Accept (sipgo transport_ws.go
	// initConnection), so an endpoint that has accepted nothing would wait
	// out the deadline and fail Start.
	if !isSecureTransport(transport) && !isWebSocketTransport(transport) {
		waitDeadline := time.Now().Add(2 * time.Second)
		for {
			if _, gerr := d.server.TransportLayer().GetConnection(transport, poolAddr); gerr == nil {
				break
			}
			if time.Now().After(waitDeadline) {
				cancel()
				return fmt.Errorf("diago %q: timeout waiting for transport pool to register listener", d.name)
			}
			runtime.Gosched()
		}
	}

	// Create Client bound to the correct source IP.
	//
	// For TLS, two ports are at play:
	// - The transport SOCKET source port (WithClientConnectionAddr) must be
	//   ephemeral because cfg.Bind is owned by the TLS listener; binding the
	//   same port for outbound would conflict.
	// - The SIP Via/Contact port advertised to peers (WithClientPort(portInt))
	//   stays at cfg.Bind so the peer knows where to reach this endpoint for
	//   in-dialog requests (BYE, re-INVITE). The DUT uses the 'n' flag
	//   (ignore port) for TLS trunk identification.
	clientAddr := poolAddr
	if isSecureTransport(transport) || isWebSocketTransport(transport) {
		clientAddr = host + ":0"
	}
	clientOpts := []sipgo.ClientOption{
		sipgo.WithClientHostname(d.advHost),
		sipgo.WithClientPort(d.advPort),
		sipgo.WithClientConnectionAddr(clientAddr),
	}
	if transport == types.TransportWSS {
		// The wss client sets each request's local address itself (see
		// pinTransport), which sipgo's connection address option would
		// overwrite. The first request dials from host with an ephemeral
		// port, the rest name the live WebSocket's own address.
		clientOpts = clientOpts[:2]
		d.wssLaddr = sip.Addr{IP: net.ParseIP(host), Hostname: host}
	}
	d.client, err = sipgo.NewClient(d.ua, clientOpts...)
	if err != nil {
		cancel()
		return fmt.Errorf("diago %q: create client: %w", d.name, err)
	}

	return nil
}

// Send transmits a SIP message (request or response) based on the step.
func (d *Diago) Send(ctx context.Context, step types.Step) error {
	if step.Type == types.StepTypeResponse {
		return d.sendResponse(ctx, d.currentCall, step)
	}
	return d.sendRequestOn(ctx, d.currentCall, step)
}

// sendRequest constructs and sends a SIP request.
func (d *Diago) sendRequestOn(ctx context.Context, c *call, step types.Step) error {
	method := sip.RequestMethod(step.Method)
	// reinviteSent is set once a re-INVITE's transaction exists; until then
	// a return drops the exchange its offer opened.
	var reinviteSent bool

	// Retransmission is UDP only (RFC 3261 §17.1.1.2). Validation checks
	// this too; a setup-resolved transport is only known here.
	if step.Retransmit > 0 && !strings.EqualFold(d.cfg.Transport, types.TransportUDP) && d.cfg.Transport != "" {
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

	// The address we advertise to the peer. Equals the bind address unless
	// the participant set advertise_sip (1:1 NAT).
	localHost, localPort := d.advHost, d.advPort

	// Determine SIP users for From/To/R-URI. Step headers can override:
	//   @header From-User: +15551234567
	//   @header To-User: +18005551234
	// From-Host and From-Display (below) override the rest of the From.
	fromUser := strings.ToLower(d.name)
	toUser := strings.ToLower(step.To)
	if v, ok := step.Headers["From-User"]; ok {
		fromUser = v
	}
	if v, ok := step.Headers["To-User"]; ok {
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
	ds := c.dialogs.Active()
	id := ds.Identity()
	// Cluster 2 BLOCKER 4 fix: in-dialog status flips on EITHER full
	// establishment (2xx + ACK) OR early-dialog identity capture
	// from a tagged 1xx (RFC 3261 §12.2). Without the early-dialog
	// clause, an early-dialog PRACK / UPDATE / re-INVITE would build
	// as an out-of-dialog request — fresh From-tag, no To-tag, no
	// Route headers — which spec-compliant peers reject.
	inDialog := id.Established || ds.IsEarlyDialog()

	// Cluster 2 BLOCKER 2: RFC 3311 §5.1 outbound UPDATE legality.
	// UPDATE is legal only AFTER the first 1xx (early-dialog) OR in
	// established dialog. Refuse to send pre-first-1xx UPDATE — emit
	// an error so the test author surfaces the protocol violation
	// rather than the harness silently producing an illegal wire
	// message.
	if method == sip.UPDATE {
		if !ds.HasFirstProvisional() && !phaseAtLeastAnswered(ds.CurrentPhase()) {
			// Codex v2 MEDIUM 6: AllowIllegal opt-out so negative
			// tests can put an illegal UPDATE on the wire and assert
			// the peer's 481 response. Log the violation so
			// assertions still have visibility into the gate
			// decision.
			if step.AllowIllegal {
				ds.LogEvent(dialog.EventUpdateRejected)
			} else {
				return fmt.Errorf("diago %q: UPDATE in phase %q without prior 1xx — RFC 3311 §5.1 prohibits UPDATE before the first provisional response (set @allow_illegal on the step to override for negative tests)", d.name, ds.CurrentPhase())
			}
		}
	}

	// Capture the peer participant name on the first INVITE so the
	// runner cleanup can construct a routable BYE without re-parsing
	// dialog identity from headers.
	if method == sip.INVITE && !inDialog && id.PeerName == "" && step.To != "" {
		ds.SetPeerName(step.To)
	}

	// Out-of-dialog INVITE: clear any prior fork-group routing state on
	// this dialog name before a new fork group forms (receive side binds
	// branches as forked responses arrive). Idempotent no-op when none.
	if method == sip.INVITE && !inDialog {
		c.dialogs.ResetForkGroup(c.dialogs.ActiveName())
	}
	// Codex v3 BLOCKER: reset the per-INVITE-transaction O/A
	// completion marker at the START of every new INVITE (initial
	// or re-INVITE). A new transaction opens a fresh O/A cycle so
	// the next 200/18x with OfferNone is once again a candidate for
	// delayed-offer 2xx (until the cycle closes again).
	//
	// A re-INVITE sent while an INVITE transaction is open in either
	// direction (RFC 3261 §14.1 forbids it; scenarios send it to test the
	// peer's 500/491) opens no cycle of its own: the latches still
	// describe the open INVITE, whose ACK needs them.
	if method == sip.INVITE && (!inDialog || ds.CurrentPhase() != dialog.PhaseUpdating) {
		ds.SetInviteOACompleted(false)
		// Same transaction lifetime: the latch describes the INVITE
		// opening here, so an early-offer re-INVITE later on the same
		// dialog does not inherit a delayed-offer ACK.
		ds.SetDelayedOfferOut(step.SDP.DelayedSDP())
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
		targetAddr = d.resolveTarget(step.To)
	}
	if targetAddr == "" {
		return fmt.Errorf("diago %q: cannot resolve target %q", d.name, step.To)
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
	if !inDialog && d.cfg.Domain != "" {
		fromHost, fromPort = d.cfg.Domain, 0
		toHost, toPort = d.cfg.Domain, 0
		destination = targetAddr
	}
	if method == sip.REGISTER {
		user := d.authUser()
		if _, ok := step.Headers["From-User"]; !ok {
			fromUser = user
		}
		if _, ok := step.Headers["To-User"]; !ok {
			toUser = user
		}
		if d.cfg.Domain == "" {
			fromHost, fromPort = localHost, 0
			toHost, toPort = localHost, 0
		}
		recipientURI = sip.Uri{Scheme: "sip", Host: toHost}
		destination = targetAddr
	}

	// From-Host / From-Display override the From only; R-URI and To still
	// address the target. A dialog's From is fixed by its creating request
	// (RFC 3261 §12.2.1.1), so a recorded one wins over step overrides.
	fromDisplay := d.name
	sticky := inDialog && id.LocalFrom.Recorded()
	if v, ok := step.Headers["From-Host"]; ok && !sticky {
		h, p, err := types.SplitAdvertiseSIP(v, 0)
		if err != nil {
			return fmt.Errorf("diago %q: From-Host %q: %w", d.name, v, err)
		}
		fromHost, fromPort = h, p
	}
	if v, ok := step.Headers["From-Display"]; ok && !sticky {
		q, err := types.QuoteDisplayName(v)
		if err != nil {
			return fmt.Errorf("diago %q: From-Display %q: %w", d.name, v, err)
		}
		fromDisplay = q
	}
	fromURI := sip.Uri{Scheme: "sip", User: fromUser, Host: fromHost, Port: fromPort}
	if sticky {
		var err error
		if fromURI, err = partyURI(id.LocalFrom); err != nil {
			return fmt.Errorf("diago %q: dialog From %q: %w", d.name, id.LocalFrom.URI, err)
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

	req := sip.NewRequest(method, recipientURI)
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
	if method == sip.INVITE && !inDialog {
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
	toDisplay, toURI := step.To, sip.Uri{Scheme: "sip", User: toUser, Host: toHost, Port: toPort}
	if inDialog && id.RemoteParty.Recorded() {
		var err error
		if toURI, err = partyURI(id.RemoteParty); err != nil {
			return fmt.Errorf("diago %q: dialog To %q: %w", d.name, id.RemoteParty.URI, err)
		}
		// STIR signs the destination on the wire.
		toDisplay, toUser = id.RemoteParty.Display, toURI.User
	}
	if method == sip.INVITE && !inDialog {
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

	// Contact header
	req.AppendHeader(&sip.ContactHeader{
		Address: sip.Uri{
			Scheme:    "sip",
			User:      strings.ToLower(d.name),
			Host:      localHost,
			Port:      localPort,
			UriParams: d.contactURIParams(),
		},
	})

	// Call-ID
	callID := sip.CallIDHeader(id.CallID)
	req.AppendHeader(&callID)

	// Register this call under its Call-ID before sending, so the response
	// goroutine (and any inbound in-dialog request) resolves back to c rather
	// than falling through to currentCall. Client-created calls are registered
	// at send; idempotent for the 1:1 path.
	d.registerCall(id.CallID, c)

	// CSeq — ACK reuses the CSeq of the INVITE it acknowledges (RFC 3261 17.1.1.3).
	var cseqVal uint32
	if method == sip.ACK {
		c.mu.Lock()
		cseqVal = c.takeAckTarget(id.CallID, id.LastInviteCSeq)
		c.mu.Unlock()
	} else {
		cseqVal = d.nextCSeqOn(c)
		if method == sip.INVITE {
			ds.SetLastInviteCSeq(cseqVal)
		}
	}
	req.AppendHeader(&sip.CSeqHeader{
		SeqNo:      cseqVal,
		MethodName: method,
	})

	// Max-Forwards
	maxfwd := sip.MaxForwardsHeader(70)
	req.AppendHeader(&maxfwd)

	// Content-Length
	cl := sip.ContentLengthHeader(0)
	req.AppendHeader(&cl)

	// Via header
	transport := strings.ToUpper(d.cfg.Transport)
	if transport == "" {
		transport = "UDP"
	}

	viaParams := sip.NewParams()
	viaParams.Add("branch", sip.GenerateBranch())
	req.AppendHeader(&sip.ViaHeader{
		ProtocolName:    "SIP",
		ProtocolVersion: "2.0",
		Transport:       transport,
		Host:            localHost,
		Port:            localPort,
		Params:          viaParams,
	})

	// Cluster 2 BLOCKER 1 + BLOCKER 2 + codex v4 BLOCKER: outbound
	// SDP attach decouples ROLE CLASSIFICATION (what does a body
	// MEAN if present?) from BODY ATTACH (should we put a body on
	// the wire?). The role decides OfferState transitions; the body
	// attach decides whether to auto-fill from LocalSDP.
	//
	//   - INVITE: auto-attaches LocalSDP on Offer/Answer (canonical
	//     INVITE carries SDP).
	//   - PRACK/UPDATE: never auto-attach. Canonical PRACK is
	//     bodyless (RFC 3262 §3); canonical UPDATE can be bodyless
	//     (RFC 3311 §5 — session-timer refresh). Authors opt-in to
	//     PRACK/UPDATE-as-offer via explicit @body / StructuredBody;
	//     the role classification still recognizes the resulting
	//     body so the OfferState machine rolls forward correctly.
	//
	// The state transition fires AFTER applyStepPayload (further
	// below) so explicit StructuredBody attaches are observed before
	// the snapshot/transition decision.
	var outboundRole SDPRole
	var generatedSDP []byte
	var ackFromFork bool
	// An ACK settles the exchange waiting on its answer: committed below
	// when written with the fork's answer, otherwise dropped.
	if method == sip.ACK && ds != nil {
		defer d.dropExchange(c, ds, cseqVal, dialog.RoleUAC)
	}
	// An in-dialog request that can carry an offer holds off auto-answered
	// refreshes from before its offer state is read until its final
	// response (refresh.go).
	endOffer := func() {}
	txStarted := false
	if inDialog && (method == sip.INVITE || method == sip.UPDATE || method == sip.PRACK) {
		endOffer = c.outboundOffer()
		defer func() {
			if !txStarted {
				endOffer()
			}
		}()
	}
	if ds != nil && (method == sip.INVITE || method == sip.PRACK || method == sip.UPDATE || method == sip.ACK) {
		outboundRole = SDPRoleForWithFlags(DirectionOutbound, string(method), 0, ds.OfferState(), ds.InviteOACompleted())
		parts := bodyParts(step)
		// PRACK/UPDATE never auto-attach, but a `generated` part is an
		// explicit opt-in to the same SDP, so produce it whenever the
		// step asks for one.
		wantSDP := AutoAttachLocalSDP(string(method), outboundRole) ||
			(hasGeneratedPart(parts) && (outboundRole == SDPRoleOffer || outboundRole == SDPRoleAnswer))
		// The ACK answer additionally requires the delayed-offer latch.
		// SDPRoleAnswer on an outbound ACK is reachable without any
		// delayed offer — an INVITE whose body holds other than exactly
		// one SDP part leaves OfferNone (sipmime.SDPFromBody yields
		// nothing), and the peer's 2xx then moves the dialog to
		// OfferRemote. Those calls must keep the bodyless ACK they send
		// today, so role alone is not a sufficient gate.
		// Nor without the 2xx's offer: OfferRemote may be a later UPDATE's.
		if method == sip.ACK && (!ds.DelayedOfferOut() || !ds.OfferIn2xx(cseqVal)) {
			wantSDP = false
		}
		// `@sdp.mode delayed` suppresses SDP GENERATION only (RFC 3261
		// §13.2.1). An explicit body from applyStepPayload below still
		// lands, and the OfferState transition keys on the SDP actually
		// on the wire, so a suppressed description leaves the dialog in
		// OfferNone and the delayed-offer rows of the role table take
		// over on the next message.
		if step.SDP.SuppressSDP() {
			wantSDP = false
		}
		if c.mediaSession() != nil && wantSDP {
			if method == sip.INVITE && inDialog && outboundRole == SDPRoleOffer {
				// A re-INVITE's offer may open an exchange; any return
				// before the transaction exists drops it.
				generatedSDP, _, err = d.buildForkOffer(c, step, ds, cseqVal, dialog.RoleUAC)
				defer func() {
					if !reinviteSent {
						d.dropExchange(c, ds, cseqVal, dialog.RoleUAC)
					}
				}()
			} else if method == sip.ACK && outboundRole == SDPRoleAnswer {
				// A bodyless re-INVITE's 2xx offer is answered from its
				// exchange, which commits once the ACK is written.
				generatedSDP, ackFromFork, err = d.buildLocalSDPFor(c, step, outboundRole, ds, ds, cseqVal, dialog.RoleUAC)
			} else {
				generatedSDP, err = d.buildLocalSDP(c, step, outboundRole, ds)
			}
			if err != nil {
				return err
			}
			// A multipart step routes this SDP into its generated
			// part instead; attaching it here would be overwritten.
			if len(parts) == 0 {
				req.SetBody(generatedSDP)
				req.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
			}
		} else if outboundRole == SDPRoleInvalid {
			log.Printf("diago %q: outbound %s in OfferState=%s — RFC 3264 forbids new SDP in this state (warn-only)",
				d.name, method, ds.OfferState())
		}
	}

	// Cluster 2 M1: PRACK outbound. RAck header per RFC 3262 §7.2
	// — "RAck: <rseq> <cseq> <method>" — built from the most recent
	// inbound reliable 1xx captured into State. If no reliable
	// provisional has been observed, skip RAck attach; sipgo will
	// emit the PRACK without it and the peer will reject with 481
	// (which the scenario can assert if testing the error path).
	if method == sip.PRACK && ds != nil {
		rseq, cseq, prevMethod := ds.LastReceivedRSeq()
		if rseq != 0 && prevMethod != "" {
			// Method is copied verbatim from the request the
			// reliable 1xx responded to (codex v1 LOW 8: RFC 3262
			// ABNF treats Method as case-sensitive for extension
			// methods; standard methods are upper-case anyway).
			rack := fmt.Sprintf("%d %d %s", rseq, cseq, prevMethod)
			req.AppendHeader(sip.NewHeader("RAck", rack))
		}
	}

	// Cluster 3 F4-r: advertise method + option-tag capabilities on
	// outbound INVITE. Allow announces methods this UA accepts (RFC
	// 3261 §20.5); Supported announces option tags (RFC 3261 §20.37,
	// e.g. "replaces" for attended-transfer scenarios). Both are
	// per-participant via cfg.AdvertiseMethods / cfg.SupportedOptionTags.
	if method == sip.INVITE {
		if hv := allowHeaderValue(d.cfg.AdvertiseMethods); hv != "" {
			req.AppendHeader(sip.NewHeader("Allow", hv))
		}
		if hv := supportedHeaderValue(&d.cfg); hv != "" {
			req.AppendHeader(sip.NewHeader("Supported", hv))
		}
	}

	// Apply custom headers and structured body.
	if err := applyStepPayload(step, generatedSDP,
		func(b []byte) { req.SetBody(b) },
		func(name, val string) { req.AppendHeader(sip.NewHeader(name, val)) },
		func(name, val string) {
			req.RemoveHeader(name)
			req.AppendHeader(sip.NewHeader(name, val))
		},
	); err != nil {
		return fmt.Errorf("diago %q: apply payload: %w", d.name, err)
	}
	// A PRACK or UPDATE without SDP opens no offer; a bodyless re-INVITE
	// still does (its 2xx carries one).
	if method != sip.INVITE && len(sdpFromMessage(req.ContentType(), req.Body())) == 0 {
		endOffer()
	}

	// Answer a pending 401/407 for this method, unless the step carries
	// the header itself.
	if err := d.applyCredentials(ds, step, req); err != nil {
		return fmt.Errorf("diago %q: digest credentials: %w", d.name, err)
	}

	// Codex v4 BLOCKER: snapshot + transition OfferState AFTER
	// applyStepPayload so explicit StructuredBody attaches (the
	// rare PRACK/UPDATE-as-offer path) are observed. Body presence
	// gates the mutation — a bodyless outbound message must NOT
	// transition state even when the table classifies it as
	// Offer/Answer.
	// Gated on extracted SDP, not body length: a multipart body carrying
	// only PIDF-LO would otherwise record an offer that was never sent.
	// An ACK's SDP answers only its 2xx's offer, never a later UPDATE's.
	if ds != nil && (method == sip.INVITE || method == sip.PRACK || method == sip.UPDATE || method == sip.ACK) &&
		(outboundRole == SDPRoleOffer || outboundRole == SDPRoleAnswer) &&
		(method != sip.ACK || ds.OfferIn2xx(cseqVal)) &&
		len(sipmime.SDPFromBody(contentTypeValue(req.ContentType()), req.Body())) > 0 {
		// ACK is deliberately excluded from the snapshot: the snapshot
		// exists so a 4xx-6xx final can roll OfferState back, keyed on
		// (cseq, method). An ACK draws no response, so a snapshot taken
		// here would stay valid indefinitely and could later be applied
		// to an unrelated transaction that reuses the number.
		if method != sip.ACK {
			var snapCSeq uint32
			if cseq := req.CSeq(); cseq != nil {
				snapCSeq = cseq.SeqNo
			}
			ds.SnapshotOfferForTransaction(snapCSeq, string(method))
		}
		ds.SetOfferState(nextOfferStateAfter(ds.OfferState(), outboundRole, DirectionOutbound))
		if outboundRole == SDPRoleAnswer {
			ds.SetInviteOACompleted(true)
		}
	}

	// STIR/SHAKEN: sign INVITE with an Identity header if configured.
	if method == sip.INVITE && d.stirSignKey != nil {
		identity, err := d.signIdentityHeader(stirTN(fromUser), []string{stirTN(toUser)})
		if err != nil {
			return fmt.Errorf("diago %q: STIR sign: %w", d.name, err)
		}
		req.AppendHeader(sip.NewHeader("Identity", identity))
	}

	// Override destination for hostnames that won't resolve locally (e.g.,
	// Contact/Record-Route hostnames from the DUT in local dev).
	d.applyHostOverride(req)

	// Capture sent headers and body for assertion evaluation. An ACK is
	// captured below, once the gate says which ACK went out.
	if method != sip.ACK {
		d.captureLastSent(c, req, nil)
	}

	// The request's own transport decides: a Route or Request-URI with
	// transport=tcp sends this over TCP whatever the participant says.
	if step.Retransmit > 0 && !strings.EqualFold(req.Transport(), types.TransportUDP) {
		return fmt.Errorf("diago %q: @retransmit needs a UDP request, this %s goes over %s", d.name, method, req.Transport())
	}

	if err := d.awaitObservedFinals(ctx); err != nil {
		return err
	}

	// ACK handling: a 2xx is ACKed here via WriteRequest; a non-2xx was
	// ACKed by sipgo's INVITE transaction (RFC 3261 17.1.1.3). The gate's
	// status decides; without a gate the dialog state is the only signal.
	if method == sip.ACK {
		c.mu.Lock()
		c.msgLog = append(c.msgLog, LoggedMessage{Direction: "outbound", Method: "ACK"})
		c.mu.Unlock()
		gate, gateErr := d.takeInviteGate(ctx, inviteFinalKey{callID: id.CallID, cseq: cseqVal})
		if gateErr != nil {
			return gateErr
		}
		acked := gate != nil && gate.status >= 300
		wire := req
		if acked {
			// sipgo's transaction sent this ACK, not the one built here.
			wire = failureAck(gate.invite, gate.final)
		}
		d.captureLastSent(c, wire, nil)
		d.captureSIPMessage(captureDirectionOutbound, wire)
		// An ACK leaving this INVITE's 2xx offer unanswered (owed: not a
		// later UPDATE's). Suppressed by the step, it arms no RTP: this side
		// never agreed to the offer.
		owed := !acked && ds.TakeOfferIn2xx(cseqVal)
		unanswered := owed && ds.DelayedOfferOut() && ds.OfferState() == dialog.OfferRemote &&
			len(sdpFromMessage(req.ContentType(), req.Body())) == 0
		armRTP := !unanswered || !step.SDP.SuppressSDP()
		// Re-snapshot Established — captureDialogState may have run
		// since the top-of-function snapshot if a 2xx arrived during
		// the build phase. Cheap RLock; the read is single-field.
		if acked || (gate == nil && !ds.Identity().Established) {
			// No FSM transition fires here — the dialog is on the
			// terminate-on-error path, not the answer-completion
			// path.
			d.initRTP(c)
			return nil
		}
		d.pinTransport(req)
		err := d.client.WriteRequest(req)
		if err == nil {
			if ackFromFork && sameAudio(generatedSDP, sdpFromMessage(req.ContentType(), req.Body())) {
				d.commitAnswerSent(c, ds, cseqVal, dialog.RoleUAC)
			}
			if generatedSDP != nil && sameAudio(generatedSDP, sdpFromMessage(req.ContentType(), req.Body())) {
				d.noteWish(c, step)
			}
			if unanswered {
				ds.LogEvent(dialog.EventOfferUnanswered)
				// A re-INVITE's unanswered offer leaves the session as it
				// was (RFC 3261 §14.1), and the next INVITE may offer.
				// An initial INVITE has no session to fall back to.
				if c.media.load().rtp != nil {
					ds.SetOfferState(dialog.OfferNone)
				}
			}
			if armRTP {
				d.initRTP(c)
			}
			// EventAckSent gated on PhaseAnswering — prevents
			// firing on edge cases like a re-ACK or an ACK after
			// the dialog already moved past Answering. Cluster 1
			// FSM expansion codex v1 MEDIUM.
			if ds.CurrentPhase() == dialog.PhaseAnswering {
				transitionOn(ds, dialog.EventAckSent)
			}
		}
		return err
	}

	// For other requests, use a transaction.
	c.mu.Lock()
	c.msgLog = append(c.msgLog, LoggedMessage{Direction: "outbound", Method: string(method)})
	c.mu.Unlock()
	d.captureSIPMessage(captureDirectionOutbound, req)

	// Capture the originating dialog BEFORE TransactionRequest so the
	// response goroutine fires FSM events against THIS dialog even if
	// SetDialog("other") switches the active dialog before the response
	// arrives. Without this capture, async response handling could route
	// EventAnswered/EventReInviteRejected/EventByeOK onto a different
	// dialog and corrupt result.DialogTransitions in multi-dialog flows.
	originDialog := ds

	// Save the INVITE request so a subsequent CANCEL can mirror its
	// Via branch, From-tag, Call-ID, and CSeq number per RFC 3261 §9.1.
	if method == sip.INVITE {
		c.mu.Lock()
		c.addPendingInvite(originDialog, req)
		c.mu.Unlock()
	}

	// Register the per-branch response channel BEFORE TransactionRequest
	// so the observer can route any response that arrives between
	// transmit and our goroutine starting to read. Buffered to handle
	// burst arrivals from a forking peer (multiple early-dialog finals
	// in rapid succession).
	var branchID string
	if v := req.Via(); v != nil {
		branchID, _ = v.Params.Get("branch")
	}
	respChan := make(chan *sip.Response, 32)
	if branchID != "" {
		d.txObserversMu.Lock()
		d.txObservers[branchID] = respChan
		d.txObserversMu.Unlock()
	}

	// The exchange holds only while the fork's offer is what goes out.
	if wire := sdpFromMessage(req.ContentType(), req.Body()); method == sip.INVITE && inDialog && generatedSDP != nil &&
		outboundRole == SDPRoleOffer && (len(wire) == 0 || !sameAudio(generatedSDP, wire)) {
		d.dropExchange(c, originDialog, cseqVal, dialog.RoleUAC)
	}

	d.pinTransport(req)
	tx, err := d.client.TransactionRequest(ctx, req)
	txStarted = err == nil
	reinviteSent = err == nil
	if err == nil && generatedSDP != nil && sameAudio(generatedSDP, sdpFromMessage(req.ContentType(), req.Body())) {
		d.noteWish(c, step)
	}
	if err != nil {
		// Clean up the saved INVITE — there is no transaction to cancel.
		if method == sip.INVITE {
			c.mu.Lock()
			c.dropPendingInvite(originDialog, cseqVal)
			c.mu.Unlock()
			d.dropExchange(c, originDialog, cseqVal, dialog.RoleUAC)
		}
		if branchID != "" {
			d.txObserversMu.Lock()
			delete(d.txObservers, branchID)
			d.txObserversMu.Unlock()
		}
		transitionOn(originDialog, dialog.EventTransportFailure)
		return fmt.Errorf("diago %q: TransactionRequest %s: %w", d.name, method, err)
	}

	// Fire send-side FSM events on the originating dialog.
	fireOnSent(originDialog, method, inDialog, cseqVal)

	// Cluster 3 REFER/NOTIFY send-side observability. These do not
	// change dialog phase; they append to the event log via LogEvent
	// (RFC 3515 + RFC 6665). Subscription is created on REFER send
	// (UAC side); UAS-side creation happens at 2xx send in
	// sendResponse to match cluster-3 v4 M8.
	switch method {
	case sip.REFER:
		// REFER's CSeq is the local subscription identifier per
		// RFC 3515 §2.4.6 (Event: refer;id=<cseq>).
		var cseqNum uint32
		if cseq := req.CSeq(); cseq != nil {
			cseqNum = cseq.SeqNo
		}
		originDialog.CreateSubscription("refer", cseqNum)
		originDialog.LogEvent(dialog.EventReferSent)
	case sip.NOTIFY:
		originDialog.LogEvent(dialog.EventNotifySent)
		if ev := sipfragEventFromBody(req.Body()); ev != "" {
			originDialog.LogEvent(ev)
		}
	}

	// Drain sipgo's tx.Responses() in a side goroutine. ClientTx.responses
	// is unbuffered and the FSM pass-up is synchronous (transaction_client_tx_fsm.go
	// fsmPassUp: select { case <-tx.done; case tx.responses <- lastResp }) —
	// failing to drain wedges the FSM goroutine + holds fsmMu, blocking
	// subsequent response delivery. Discarded here; the observer is
	// authoritative for delivery up to our receive path.
	//
	// Terminates on tx.Done(); sipgo's delete() closes tx.done but does NOT
	// close tx.responses (transaction_client_tx.go:223-256), so iterating
	// `for range tx.Responses()` would leak a goroutine per request.
	//
	// For an INVITE the first final opens the gate; on WS/WSS a rejected
	// transaction is terminated first so a retransmitted final cannot ACK
	// again. A gate that never saw a final is dropped here.
	var gate *inviteGate
	gateKey := inviteFinalKey{callID: id.CallID, cseq: cseqVal}
	if method == sip.INVITE {
		gate = &inviteGate{done: make(chan struct{}), invite: req}
		d.inviteFinalsMu.Lock()
		d.inviteFinals[gateKey] = gate
		d.inviteFinalsMu.Unlock()
	}
	webSocket := d.isWebSocket()
	go func() {
		txResponses := tx.Responses()
		txDone := tx.Done()
		pending := gate // nil once open
		for {
			select {
			case res := <-txResponses:
				if res != nil && res.StatusCode >= 200 {
					endOffer()
				}
				if pending == nil || res == nil || res.StatusCode < 200 {
					continue
				}
				pending.status = res.StatusCode
				pending.final = res
				if webSocket && res.StatusCode >= 300 {
					tx.Terminate()
				}
				if inviteGateHooks.beforeRelease != nil {
					inviteGateHooks.beforeRelease()
				}
				close(pending.done)
				pending = nil
			case <-txDone:
				endOffer()
				if pending != nil {
					pending.err = errors.New("transaction ended before a final response")
					close(pending.done)
					d.inviteFinalsMu.Lock()
					if d.inviteFinals[gateKey] == pending {
						delete(d.inviteFinals, gateKey)
					}
					d.inviteFinalsMu.Unlock()
				}
				return
			}
		}
	}()

	// Drain observer-fed responses (BLOCKER fix: see observeMessage).
	// For 2xx responses to INVITE, capture dialog state (To-tag,
	// Record-Route, Contact) for subsequent in-dialog requests.
	//
	// Forking receive side (B4): each response is routed by its To-tag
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
	// Resolve the fork-group parent ALIAS from originDialog. After a
	// prior Promote, originDialog.Name can be the promoted branch's
	// key ("alias#tag") rather than the alias itself; using that as
	// the parent would scope the new fork group under the branch key
	// and silently leave the alias's routing state stale. Same bug
	// class as the inbound ResetForkGroup site.
	parentName := forkParentName(originDialog)
	// Closed once the @retransmit copies are written; the drain stays up
	// until then so a response to a late copy still reaches the steps.
	var copiesDone chan struct{}
	if step.Retransmit > 0 {
		copiesDone = make(chan struct{})
	}
	go func() {
		// A transaction that ended without a final, or a cancelled run,
		// leaves no exchange open; after a final this is a no-op.
		if method == sip.INVITE && inDialog {
			defer d.dropOwnOffer(c, originDialog, cseqVal)
		}
		defer func() {
			if branchID != "" {
				d.txObserversMu.Lock()
				delete(d.txObservers, branchID)
				d.txObserversMu.Unlock()
			}
		}()
		// A byte-identical response is a retransmission (RFC 3261 §17.2,
		// §13.3.1.4): logged for the audit to skip, and dropped. A hash is
		// kept, as an INVITE's drain lives until Timer M.
		seed := maphash.MakeSeed()
		seenResponse := make(map[uint64]bool)
		handle := func(res *sip.Response) {
			if res.StatusCode >= 200 {
				// After this response's offer state is settled: steps see it
				// here before sipgo's tx.Responses does.
				defer endOffer()
			}
			wire := maphash.String(seed, res.String())
			if seenResponse[wire] {
				c.mu.Lock()
				e := d.inboundLog(res)
				e.Retransmit = true
				c.msgLog = append(c.msgLog, e)
				c.mu.Unlock()
				d.captureSIPMessage(captureDirectionInbound, res)
				return
			}
			seenResponse[wire] = true
			c.mu.Lock()
			c.msgLog = append(c.msgLog, d.inboundLog(res))
			c.mu.Unlock()
			if gate != nil && res.StatusCode >= 300 {
				d.inviteFinalsMu.Lock()
				gate.observed = true
				d.inviteFinalsMu.Unlock()
			}
			d.captureSIPMessage(captureDirectionInbound, res)
			recordChallenge(originDialog, method, res)

			// Resolve which branch State this response belongs to.
			// Tagless responses (e.g. 100 Trying) route to the parent.
			respDialog := originDialog
			var toTag string
			if method == sip.INVITE {
				if to := res.To(); to != nil {
					toTag, _ = to.Params.Get("tag")
				}
				if toTag != "" {
					c.mu.Lock()
					if b := c.dialogs.EnsureBranch(parentName, toTag); b != nil {
						respDialog = b
					}
					c.mu.Unlock()
				}
			}

			if method == sip.INVITE && res.StatusCode >= 200 && res.StatusCode < 300 {
				captureDialogState(respDialog, req, res)
				// Promote the answered branch so the parent name now
				// resolves to it; subsequent in-dialog ACK/BYE build
				// from its tags/RouteSet/RemoteURI. No-op for non-
				// forked / branch-zero.
				if toTag != "" {
					c.mu.Lock()
					c.dialogs.Promote(parentName, toTag)
					c.mu.Unlock()
				}
			}
			// Cluster 2 F1: early-dialog capture from tagged 1xx
			// (RFC 3261 §12.2). Distinct from the 2xx capture above
			// — early-dialog flag flips, Established stays false until
			// 2xx + ACK. Subsequent PRACK/UPDATE in early-dialog
			// (RFC 3262 + RFC 3311 §5.1) build via the in-dialog
			// path using these captured fields.
			if method == sip.INVITE && res.StatusCode >= 100 && res.StatusCode < 200 && toTag != "" {
				captureEarlyDialogFromResponse(respDialog, res)
			}
			// Cluster 2 M1: reliable 1xx capture. When inbound 1xx
			// carries Require:100rel + RSeq, stash for the PRACK
			// builder (RFC 3262 §7.2: RAck = rseq cseq method) and
			// log EventReliableProvisional for assertion visibility.
			if method == sip.INVITE && res.StatusCode >= 100 && res.StatusCode < 200 {
				captureInboundReliableProvisional(respDialog, req, res)
			}
			// Cluster 2 BLOCKER 1 + HIGH 5: OfferState transition on
			// respDialog (the correctly-scoped dialog), NOT Active().
			// Invalid+body → fire EventSdpRoleViolation on this
			// dialog. Offer/Answer → transition state. The returned
			// role is carried on incomingMsg so matchMsg gates
			// RemoteSDP against the PRE-transition state — keeping
			// the RemoteSDP call in the test-goroutine path avoids
			// racing the diago-media MonitorBackground goroutine.
			// SDP in an unreliable 18x is a preview, not an offer or answer
			// (RFC 6337 §3.1.1): it moves no O/A state. Early media still
			// applies it before RTP arms (matchMsg).
			resSDP := sdpFromMessage(res.ContentType(), res.Body())
			roleBody := resSDP
			if method == sip.INVITE && res.StatusCode > 100 && res.StatusCode < 200 {
				if _, reliable := reliableProvisional(res); !reliable {
					roleBody = nil
				}
			}
			respRole := applyInboundSDPRole(respDialog, DirectionInbound, string(method), res.StatusCode, roleBody)
			d.noteInboundSDP(c, respDialog, resSDP)
			success := res.StatusCode >= 200 && res.StatusCode < 300
			// A 2xx offer is owed its answer by the ACK, which takes this.
			if method == sip.INVITE && success && respRole == SDPRoleOffer && len(resSDP) > 0 && respDialog != nil {
				respDialog.SetOfferIn2xx(cseqNo(res))
			}
			// Cluster 2 BLOCKER 3 (codex v2): transactional OfferState.
			// On 2xx-6xx final for the transaction that produced an
			// outbound offer/answer, clear or roll back the snapshot.
			// 2xx → cycle completed, clear snapshot. 3xx-6xx → cycle
			// failed, roll OfferState back to the pre-send value so
			// the next INVITE can offer cleanly per RFC 3264 §5.6.
			if respDialog != nil && res.StatusCode >= 200 {
				var respCSeq uint32
				if cseq := res.CSeq(); cseq != nil {
					respCSeq = cseq.SeqNo
				}
				switch {
				case res.StatusCode >= 200 && res.StatusCode < 300:
					// Codex v3 HIGH 2: keyed clear so a 2xx for an
					// unrelated tx cannot erase a snapshot held by
					// a concurrently in-flight INVITE/PRACK/UPDATE.
					respDialog.ClearOfferSnapshot(respCSeq, string(method))
				case res.StatusCode >= 300:
					respDialog.RollbackOfferIfPending(respCSeq, string(method))
				}
				// Kept only when the offer was answered, by this 2xx or a
				// reliable 18x: a 2xx that never answered leaves media as is.
				if method == sip.INVITE {
					c.settleOfferSDP(req, res.StatusCode, respDialog.InviteOACompleted())
				}
			}
			// Clean up saved INVITE on any final response (2xx-6xx) — the
			// transaction is complete and no further CANCEL is meaningful.
			// Keyed by the parent pointer captured at send time; multiple
			// branch finals make this a (safe) repeated no-op delete.
			// A re-INVITE's final settles its exchange before the step sees
			// it: a 2xx answer commits, a 2xx offer (to a bodyless one)
			// opens the exchange its ACK answers, anything else drops ours.
			if method == sip.INVITE && inDialog && res.StatusCode >= 200 {
				switch {
				case success && len(resSDP) > 0 && respRole == SDPRoleAnswer:
					d.commitOnAnswer(c, originDialog, cseqNo(res), dialog.RoleUAC, resSDP)
				case success && len(resSDP) > 0 && respRole == SDPRoleOffer:
					d.dropOwnOffer(c, originDialog, cseqNo(res))
					d.openAnswerExchange(c, originDialog, cseqNo(res), dialog.RoleUAC, resSDP)
				default:
					d.dropOwnOffer(c, originDialog, cseqNo(res))
				}
			}
			if method == sip.INVITE && res.StatusCode >= 200 {
				c.mu.Lock()
				c.dropPendingInvite(originDialog, cseqNo(res))
				// Before the step can see the final, so its ACK step
				// finds it.
				c.noteInviteFinal(msgCallID(res), cseqNo(res))
				c.mu.Unlock()
			}
			fireOnReceived(respDialog, method, res, inDialog)
			d.resolveInboundCall(msgCallID(res)).incoming <- incomingMsg{response: res, sdpRole: respRole}
		}
		// finalDrain reads everything still buffered in respChan with no
		// blocking. Used on the grace-elapsed exit path so a response that
		// landed in the buffer during the grace window is not dropped just
		// because the runtime's select picked <-grace over <-respChan.
		finalDrain := func() {
			for {
				select {
				case res := <-respChan:
					handle(res)
				default:
					return
				}
			}
		}
		var grace <-chan time.Time
		var copiesPending <-chan struct{}
		txDone := tx.Done()
		for {
			select {
			case <-ctx.Done():
				// Explicitly terminate the sipgo client TX so its tx.done
				// closes; otherwise the drainer goroutine above stays
				// parked on the unbuffered tx.responses channel until a
				// natural Timer (B / D / M) fires, leaking one goroutine
				// per cancelled request. ctx cancellation alone does NOT
				// propagate into the TX lifetime — sipgo only uses ctx
				// during TransactionRequest setup (client.go:147-175,
				// transaction_layer.go:257-305).
				tx.Terminate()
				finalDrain()
				return
			case <-txDone:
				txDone = nil
				if copiesDone != nil {
					copiesPending = copiesDone
				} else if grace == nil {
					grace = time.After(100 * time.Millisecond)
				}
			case <-copiesPending:
				copiesPending = nil
				if grace == nil {
					grace = time.After(100 * time.Millisecond)
				}
			case <-grace:
				finalDrain()
				return
			case res := <-respChan:
				handle(res)
			}
		}
	}()

	if step.Retransmit > 0 {
		// In the background, so the step does not wait count x delay;
		// AwaitRetransmits collects it, and the scenario context bounds it.
		c.retransmits.Add(1)
		go func() {
			defer c.retransmits.Done()
			defer close(copiesDone)
			if err := d.retransmit(ctx, c, step, req); err != nil {
				c.mu.Lock()
				if c.retransmitErr == nil {
					c.retransmitErr = err
				}
				c.mu.Unlock()
			}
		}()
	}
	return nil
}

// retransmit writes step.Retransmit byte-exact copies of req straight to
// the transport, RetransmitDelay before each: a copy through the client
// transaction would be a new transaction.
func (d *Diago) retransmit(ctx context.Context, c *call, step types.Step, req *sip.Request) error {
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
		c.mu.Lock()
		c.msgLog = append(c.msgLog, LoggedMessage{Direction: "outbound", Method: string(req.Method), Retransmit: true})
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
	c.msgLog = append(c.msgLog, LoggedMessage{Direction: "outbound", Method: "CANCEL"})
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
				c.msgLog = append(c.msgLog, d.inboundLog(res))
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

// FSM event wiring is UAC-side only — events are defined from the
// caller's perspective (EventInviteSent = "this endpoint sent the INVITE",
// EventAnswered = "this endpoint received the 2xx", etc.). UAS-side
// dialogs (where this endpoint RECEIVES an INVITE rather than sending one)
// have no parallel event set in pkg/dialog/state.go today and remain at
// PhaseInit. Queued as a future workstream.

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

// partyURI parses a dialog party's recorded URI.
func partyURI(p dialog.FromIdentity) (sip.Uri, error) {
	var u sip.Uri
	err := sip.ParseUri(p.URI, &u)
	return u, err
}

// cseqNo returns a message's CSeq number, 0 without one.
func cseqNo(m interface{ CSeq() *sip.CSeqHeader }) uint32 {
	if h := m.CSeq(); h != nil {
		return h.SeqNo
	}
	return 0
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
		// Cluster 2 M2: outbound PRACK observability — no phase
		// transition (PRACK lives inside whatever phase the dialog
		// is in, typically PhaseEarly).
		ds.LogEvent(dialog.EventPrackSent)
	case sip.UPDATE:
		// Cluster 2 M3: outbound UPDATE observability — no phase
		// transition. UPDATE in established dialog could be modeled
		// as PhaseUpdating-like glare gate (reusing re-INVITE
		// machinery) but cluster 2 v8 opted not to add a new phase.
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
			// 487 Request Terminated: cancellation confirmed.
			// Cluster 1 FSM expansion: was EventCancelled (which now
			// goes Cancelling → Cancelled is the desired outcome).
			// Fire EventCancelConfirmed to move from PhaseCancelling
			// to terminal PhaseCancelled.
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
		// Cluster 3 M8: observability only. 2xx-to-REFER does NOT
		// transition the Subscription's RFC state (codex v1 BLOCKER —
		// RFC 6665 §4.1.3 derives state from the Subscription-State
		// header in NOTIFY). Just log.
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
		// Cluster 2 M2: 200 to PRACK is the standard acknowledgement.
		// Non-2xx is unusual (typically 481 if RAck mismatched).
		if status >= 200 && status < 300 {
			ds.LogEvent(dialog.EventPrackAcked)
		}
	case sip.UPDATE:
		// Cluster 2 M3: UPDATE response observability.
		switch {
		case status >= 200 && status < 300:
			ds.LogEvent(dialog.EventUpdateAccepted)
		case status >= 300:
			ds.LogEvent(dialog.EventUpdateRejected)
		}
	}
}

// directionIsHeld reports whether an SDP body indicates a "hold"-style
// media direction (a=inactive, a=sendonly, or a=recvonly). Returns false
// for a=sendrecv or no direction attribute (treated as "active media").
//
// Limitation: this is a shallow scan — any a=inactive/sendonly/recvonly
// line anywhere in the body returns true. For SDP with multiple m= sections
// where some streams are held and others are not, this would misclassify.
// Acceptable for sipmaid's current single-m= scenarios; revisit if
// multi-stream SDP becomes a test target.
func directionIsHeld(body []byte) bool {
	for _, raw := range strings.Split(string(body), "\r\n") {
		line := strings.TrimSpace(raw)
		switch line {
		case "a=inactive", "a=sendonly", "a=recvonly":
			return true
		}
	}
	return false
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
	var localTag, remoteTag, remoteURI string

	// Our From-tag (we sent the INVITE).
	if from := res.From(); from != nil {
		if tag, ok := from.Params.Get("tag"); ok {
			localTag = tag
		}
	}

	// Remote To-tag from the 2xx.
	if to := res.To(); to != nil {
		if tag, ok := to.Params.Get("tag"); ok {
			remoteTag = tag
		}
	}

	// Remote Contact — used as R-URI for in-dialog requests.
	if contact := res.Contact(); contact != nil {
		remoteURI = contact.Address.String()
	}

	// Record-Route → Route set. For UAC, reverse the order (per RFC 3261 12.1.2).
	var routeSet []string
	for _, h := range res.GetHeaders("Record-Route") {
		rr, ok := h.(*sip.RecordRouteHeader)
		if !ok {
			continue
		}
		routeSet = append(routeSet, rr.Address.String())
	}
	// Reverse for UAC.
	for i, j := 0, len(routeSet)-1; i < j; i, j = i+1, j-1 {
		routeSet[i], routeSet[j] = routeSet[j], routeSet[i]
	}

	// Atomic write through State.identityMu — the response goroutine
	// otherwise races with sendRequest reading these fields to build
	// in-dialog requests on the same State.
	ds.CaptureFromResponse(localTag, remoteTag, remoteURI, routeSet)
}

// routeInboundNotifyToSubscription dispatches an inbound NOTIFY to a
// Subscription on the dialog and updates its state per the request's
// headers. Cluster 3 M7: matching is RFC 6665 §4.1.3 in-dialog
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
	// Refer-event has no reopen path (codex v3 MEDIUM): once a
	// subscription is terminated, ignore subsequent NOTIFYs that
	// claim a non-terminated state.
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
	if value == "" {
		return "", 0, false
	}
	parts := strings.Split(value, ";")
	event = strings.TrimSpace(parts[0])
	if event == "" {
		return "", 0, false
	}
	for _, p := range parts[1:] {
		p = strings.TrimSpace(p)
		const prefix = "id="
		if strings.HasPrefix(p, prefix) {
			n, err := strconv.ParseUint(p[len(prefix):], 10, 32)
			if err == nil {
				id = uint32(n)
			}
		}
	}
	return event, id, true
}

// parseSubscriptionStateHeader extracts state token + reason param
// from a Subscription-State header value per RFC 6665 §4.1.3.
// Examples: "active", "active;expires=600", "terminated;reason=noresource".
// Returns (stateToken, reason, ok). reason is "" when not present.
func parseSubscriptionStateHeader(value string) (token string, reason string, ok bool) {
	if value == "" {
		return "", "", false
	}
	parts := strings.Split(value, ";")
	token = strings.ToLower(strings.TrimSpace(parts[0]))
	if token == "" {
		return "", "", false
	}
	for _, p := range parts[1:] {
		p = strings.TrimSpace(p)
		const prefix = "reason="
		if strings.HasPrefix(p, prefix) {
			reason = strings.TrimSpace(p[len(prefix):])
		}
	}
	return token, reason, true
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
// malformed value. Method is preserved verbatim (case-sensitive per
// RFC 3262 ABNF — codex v1 LOW 8).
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

// reliableProvisionalAllowed reports whether sipmaid should attach
// RSeq + Require:100rel to an outbound 1xx response. Three gates per
// RFC 3262 + cluster 2 v9 plan:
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
	if !cfg.Reliable100rel || cfg.WebexProfileSuppresses100rel() {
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
// instances (e.g., Supported: replaces ⏎ Supported: 100rel). Codex v2
// LOW 8b: scan EVERY instance via GetHeaders, not just the first.
func optionTagPresent(msg sip.Message, headerName, tag string) bool {
	for _, h := range msg.GetHeaders(headerName) {
		for _, raw := range strings.Split(h.Value(), ",") {
			if strings.EqualFold(strings.TrimSpace(raw), tag) {
				return true
			}
		}
	}
	return false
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

// uint32ToDecStr renders a uint32 as decimal without dragging in
// strconv at every call site. Avoids the test-file uint32ToDec
// duplicate (which was previously private to the refer_test file).
func uint32ToDecStr(v uint32) string {
	return strconv.FormatUint(uint64(v), 10)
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
// corresponding REFER lifecycle event (cluster 3 M3). Returns the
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

// defaultAdvertiseMethods is the cumulative default Allow header
// value when Participant.AdvertiseMethods is unset. Cluster 2 adds
// PRACK + UPDATE on top of cluster 3's REFER + NOTIFY (additive merge
// per cluster-3 v9 cross-plan reconciliation).
var defaultAdvertiseMethods = []string{
	"INVITE", "ACK", "BYE", "CANCEL", "OPTIONS",
	"REFER", "NOTIFY", // cluster 3
	"PRACK", "UPDATE", // cluster 2
}

// allowHeaderValue renders the Allow header value (RFC 3261 §20.5)
// from a participant's configured AdvertiseMethods. Empty config
// falls back to defaultAdvertiseMethods so endpoints announce the
// full method set without per-participant boilerplate.
func allowHeaderValue(methods []string) string {
	if len(methods) == 0 {
		methods = defaultAdvertiseMethods
	}
	return strings.Join(methods, ", ")
}

// supportedHeaderValue renders the Supported header value (RFC 3261
// §20.37) from a participant's configured SupportedOptionTags plus
// implicit tags driven by other Participant fields (cluster 2: the
// 100rel tag when Reliable100rel=true). Returns "" — header omitted
// entirely — when no tags are advertised, so non-transfer /
// non-rel1xx scenarios remain wire-clean.
//
// The "webex" carrier profile suppresses 100rel even when
// Reliable100rel=true (Cisco Local Gateway "rel1xx disable" trunk
// policy); resolved via Participant.WebexProfileSuppresses100rel.
func supportedHeaderValue(p *types.Participant) string {
	if p == nil {
		return ""
	}
	tags := append([]string(nil), p.SupportedOptionTags...)
	if p.Reliable100rel && !p.WebexProfileSuppresses100rel() {
		// Avoid double-add if the caller already listed it.
		if !containsString(tags, "100rel") {
			tags = append(tags, "100rel")
		}
	}
	if len(tags) == 0 {
		return ""
	}
	return strings.Join(tags, ", ")
}

// containsString reports whether haystack contains needle. Tiny helper
// to avoid pulling in slices.Contains across pre-1.21 builds.
func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

// captureInboundReliableProvisional reads RSeq + Require:100rel from
// an inbound 1xx response and stashes them on the dialog so the PRACK
// builder can render RAck per RFC 3262 §7.2. Fires
// EventReliableProvisional if the response is actually reliable;
// non-reliable 1xx (no Require:100rel) is ignored. Cluster 2 M1.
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

func captureInboundReliableProvisional(ds *dialog.State, req *sip.Request, res *sip.Response) {
	if ds == nil || res == nil || req == nil {
		return
	}
	rseq, ok := reliableProvisional(res)
	if !ok {
		return
	}
	var reqCSeq uint32
	if cseq := req.CSeq(); cseq != nil {
		reqCSeq = cseq.SeqNo
	}
	ds.SetLastReceivedRSeq(rseq, reqCSeq, string(req.Method))
	ds.LogEvent(dialog.EventReliableProvisional)
}

// captureEarlyDialogFromResponse captures the early-dialog identifiers
// from a tagged 1xx response on the UAC side (RFC 3261 §12.2). Flips
// earlyDialog=true so subsequent PRACK/UPDATE/re-INVITE in the
// early-dialog state can build via the in-dialog code path with the
// captured To-tag, RemoteURI, and RouteSet. Established stays false
// until 2xx + ACK (set by captureDialogState on the 2xx). Cluster 2 F1.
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
	var localTag, remoteTag, remoteURI string
	if from := res.From(); from != nil {
		if tag, ok := from.Params.Get("tag"); ok {
			localTag = tag
		}
	}
	if to := res.To(); to != nil {
		if tag, ok := to.Params.Get("tag"); ok {
			remoteTag = tag
		}
	}
	if contact := res.Contact(); contact != nil {
		remoteURI = contact.Address.String()
	}
	var routeSet []string
	for _, h := range res.GetHeaders("Record-Route") {
		rr, ok := h.(*sip.RecordRouteHeader)
		if !ok {
			continue
		}
		routeSet = append(routeSet, rr.Address.String())
	}
	// UAC direction: Record-Route reversed per RFC 3261 §12.1.2.
	for i, j := 0, len(routeSet)-1; i < j; i, j = i+1, j-1 {
		routeSet[i], routeSet[j] = routeSet[j], routeSet[i]
	}
	// Use CaptureFromResponse but immediately undo the Established
	// flip — we want early-dialog identity without claiming
	// established. The atomic write under identityMu prevents partial
	// reads; SetEstablished(false) + SetEarlyDialog(true) finishes
	// the state.
	ds.CaptureFromResponse(localTag, remoteTag, remoteURI, routeSet)
	ds.SetEstablished(false)
	ds.SetEarlyDialog(true)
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
	var callID, remoteTag, remoteURI string

	if cid := req.CallID(); cid != nil {
		callID = cid.Value()
	}
	// UAC's From-tag is the UAS's RemoteTag.
	if from := req.From(); from != nil {
		if tag, ok := from.Params.Get("tag"); ok {
			remoteTag = tag
		}
	}
	// UAC's Contact is the URI UAS targets for in-dialog requests.
	if contact := req.Contact(); contact != nil {
		remoteURI = contact.Address.String()
	}
	// Record-Route → Route set, IN ORDER for UAS (RFC 3261 §12.1.1).
	var routeSet []string
	for _, h := range req.GetHeaders("Record-Route") {
		rr, ok := h.(*sip.RecordRouteHeader)
		if !ok {
			continue
		}
		routeSet = append(routeSet, rr.Address.String())
	}

	ds.CaptureFromRequest(callID, remoteTag, remoteURI, routeSet)
	// The UAS's local URI is the INVITE's To (RFC 3261 §12.1.1): its
	// in-dialog requests carry it as From, whatever their step overrides.
	if to := req.To(); to != nil {
		ds.SetLocalFrom(dialog.FromIdentity{Display: to.DisplayName, URI: to.Address.String()})
	}
	if from := req.From(); from != nil {
		ds.SetRemoteParty(dialog.FromIdentity{Display: from.DisplayName, URI: from.Address.String()})
	}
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

// respondTo sends step's response on pt, a transaction already claimed: by
// waitForPendingTx for a step, or by the handler for a refresh it answers.
func (d *Diago) respondTo(ctx context.Context, c *call, pt pendingTransaction, step types.Step) error {
	var err error
	// Closed on a final response so the handler goroutine can return.
	doneCh := pt.done

	reason := step.Method
	if reason == "" {
		reason = reasonPhrase(step.StatusCode)
	}

	// Resolve respDialog FIRST (codex v3 HIGH 1) so the SDP role
	// computation + OfferState mutations target the correctly-scoped
	// dialog. For non-branched steps respDialog == pt.dialog; for
	// branched steps it is the per-branch State so a forked response
	// does not corrupt the parent's OfferState.
	respDialog := pt.dialog
	var sentToTag string
	if step.Branch != "" {
		parent := forkParentName(pt.dialog)
		bs, tag := c.dialogs.ResolveOrCreateBranch(parent, step.Branch, func() string {
			return sip.GenerateTagN(16)
		})
		if bs != nil {
			respDialog = bs
		}
		sentToTag = tag
		if respDialog != nil {
			respDialog.SetLocalTag(tag)
		}
	} else if pt.dialog != nil {
		sentToTag = pt.dialog.EnsureLocalTag(func() string {
			return sip.GenerateTagN(16)
		})
	}

	// Cluster 2 BLOCKER 1 + BLOCKER 2 (codex v2): outbound response
	// SDP attach covers every (method, status-class) combination that
	// legitimately carries SDP per the SDPRoleFor table:
	//   - INVITE 2xx — answer (offer=Remote) or delayed-offer (offer=None)
	//   - INVITE reliable 1xx — answer or delayed-offer (RFC 3262 §3)
	//   - PRACK 2xx — answer when PRACK responded a reliable-1xx offer
	//   - UPDATE 2xx — answer to the UPDATE request's offer
	//
	// Consult SDPRoleFor before attaching the body so the response
	// doesn't put illegal SDP on the wire. The role also drives the
	// OfferState transition. Invalid is logged + body suppressed.
	var sdpBody []byte
	var answeredFromFork, offeredFromFork, preview bool
	var responseRole SDPRole
	// An overlapping re-INVITE's response carries no generated SDP and
	// moves no O/A state: the owner's exchange holds both.
	if c.mediaSession() != nil && respDialog != nil && !pt.overlap {
		responseRole = SDPRoleForWithFlags(DirectionOutbound, string(pt.req.Method), step.StatusCode, respDialog.OfferState(), respDialog.InviteOACompleted())
		// Codex v8 + v9 BLOCKER: only effectively-reliable 1xx
		// carry SDP per RFC 3262 §3. "Effectively reliable" means
		// the scenario marked @reliable AND the peer's INVITE
		// advertised support (Supported:100rel or Require:100rel
		// — reliableProvisionalAllowed). 100 Trying is NEVER
		// effectively reliable (hop-by-hop per RFC 3262 §3).
		//
		// Non-effectively-reliable 1xx must stay bodyless even when
		// the role table classifies the body as Answer/Offer —
		// otherwise sipmaid silently puts SDP on every 18x and
		// auto-latches inviteOACompleted, corrupting the canonical
		// "180 (no SDP) → 200 (answer)" early-offer flow.
		is1xx := step.StatusCode >= 100 && step.StatusCode < 200
		// Codex v10 HIGH: mirror the RSeq/Require negotiation gate
		// (pt.req.Method == INVITE). Reliable provisional responses
		// are an INVITE-only feature per RFC 3262 §3; a PRACK/UPDATE
		// request paired with a scripted @reliable 1xx must NOT
		// auto-attach SDP (the RSeq/Require headers would be
		// suppressed downstream — producing the same half-reliable
		// shape the v9 fix removed for the canonical INVITE path).
		effectivelyReliable := step.StatusCode > 100 && step.StatusCode < 200 &&
			step.Reliable && pt.req != nil && pt.req.Method == sip.INVITE &&
			reliableProvisionalAllowed(d.cfg, pt.req, step.AllowIllegal)
		if is1xx && !effectivelyReliable {
			responseRole = SDPRoleNone
			// An early-media preview renders the description to come, the
			// answer or (to a bodyless INVITE) the 2xx's offer, and keeps no
			// offer/answer state (RFC 6337 §3.1.1). Only an answer's starts
			// media: an offer's still waits for the ACK.
			if step.SDP != nil && step.SDP.Preview {
				role := SDPRoleAnswer
				if len(sdpFromMessage(pt.req.ContentType(), pt.req.Body())) == 0 {
					role = SDPRoleOffer
				}
				preview = role == SDPRoleAnswer
				var derr error
				if sdpBody, _, derr = d.buildLocalSDPFor(c, step, role, respDialog, nil, 0, dialog.RoleNone); derr != nil {
					return derr
				}
			}
		}
		switch responseRole {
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
			if xcseq != 0 && responseRole == SDPRoleOffer && !pt.overlap && respDialog.CurrentPhase() == dialog.PhaseUpdating {
				// The 2xx to a bodyless re-INVITE offers from a fork; the
				// ACK's answer settles it.
				sdpBody, offeredFromFork, derr = d.buildForkOffer(c, step, pt.dialog, xcseq, dialog.RoleUAS)
			} else {
				sdpBody, answeredFromFork, derr = d.buildLocalSDPFor(c, step, responseRole, respDialog, pt.dialog, xcseq, dialog.RoleUAS)
			}
			if derr != nil {
				return derr
			}
		case SDPRoleInvalid:
			log.Printf("diago %q: outbound %d %s in OfferState=%s — RFC 3264 violation (warn-only, body suppressed)",
				d.name, step.StatusCode, pt.req.Method, respDialog.OfferState())
		}
	} else if respDialog != nil && c.mediaSession() == nil && pt.req != nil &&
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

	// A multipart step routes sdpBody into its generated part in
	// applyStepPayload, so the response starts bodyless here and the
	// OfferState transition moves below that call, where the assembled
	// body can be inspected.
	parts := bodyParts(step)
	initialBody := sdpBody
	if len(parts) > 0 {
		initialBody = nil
	}

	res := sip.NewResponseFromRequest(pt.req, step.StatusCode, reason, initialBody)
	if len(initialBody) > 0 && respDialog != nil {
		res.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	}

	// Stabilize the To-tag across all responses to this transaction
	// (RFC 3261 §8.2.6.2). NewResponseFromRequest adds a FRESH uuid per
	// call, so without this a UAS sending 180 then 183 (or 200) would
	// emit DIFFERENT To-tags — RFC-non-compliant and indistinguishable
	// from a fork to a receive-side matcher.
	//
	// respDialog + sentToTag were resolved at the top of sendResponse
	// (codex v3 HIGH 1) so SDP-role mutations target the branch-scoped
	// dialog. The To-tag stamping below uses sentToTag from that
	// resolution step.
	// An in-dialog request already carries our tag, and the response echoes it.
	if sentToTag != "" && !hasToTag(pt.req) {
		if to := res.To(); to != nil {
			to.Params.Add("tag", sentToTag)
		}
	}

	// Add Contact header on 2xx responses so the remote side knows where to
	// send in-dialog requests (BYE). Required by RFC 3261 13.3.1.4.
	if step.StatusCode >= 200 && step.StatusCode < 300 {
		res.AppendHeader(&sip.ContactHeader{
			Address: sip.Uri{
				Scheme:    "sip",
				User:      strings.ToLower(d.name),
				Host:      d.advHost,
				Port:      d.advPort,
				UriParams: d.contactURIParams(),
			},
		})
	}

	// Cluster 2 M1 + HIGH 4: reliable 1xx (RFC 3262). Gates per the
	// RFC and the v9 plan:
	//   1. 100 Trying is hop-by-hop only (RFC 3262 §3) — never
	//      reliable, regardless of @reliable annotation.
	//   2. Participant must opt into Reliable100rel — otherwise even
	//      a scripted @reliable is a no-op (matches the Webex
	//      rel1xx-disable profile and prevents authors from sending
	//      reliable responses on endpoints that haven't advertised
	//      support).
	//   3. Peer INVITE must have advertised Supported:100rel or
	//      Require:100rel — RFC 3262 §3: "Reliability SHOULD NOT
	//      be used for provisional responses sent to a UAC that
	//      did not indicate support." Use the captured inbound
	//      INVITE headers via pt.req.
	// Codex v2 MEDIUM 7: reliable provisionals are an INVITE feature
	// per RFC 3262 §3. A 1xx to PRACK/UPDATE/OPTIONS must not carry
	// RSeq+Require:100rel even if the scenario asked for @reliable; the
	// pending request's method gates the entire reliable path.
	if step.Reliable && step.StatusCode > 100 && step.StatusCode < 200 && pt.dialog != nil &&
		pt.req != nil && pt.req.Method == sip.INVITE {
		if reliableProvisionalAllowed(d.cfg, pt.req, step.AllowIllegal) {
			rseq := pt.dialog.NextOutboundRSeq(initialRSeq)
			// Capture the CSeq+method of the request this 1xx
			// responds to so an inbound PRACK can be validated
			// against the full RAck triplet (codex v2 HIGH 4).
			var reqCSeq uint32
			var reqMethod string
			if cseq := pt.req.CSeq(); cseq != nil {
				reqCSeq = cseq.SeqNo
				reqMethod = string(cseq.MethodName)
			}
			pt.dialog.RecordSentReliableProvisional(rseq, reqCSeq, reqMethod)
			res.AppendHeader(sip.NewHeader("RSeq", uint32ToDecStr(rseq)))
			res.AppendHeader(sip.NewHeader("Require", "100rel"))
			// Contact header for early-dialog peer routing: RFC 3261
			// §13.2 says the UAS includes Contact in any 18x with a
			// To-tag so the peer (and proxies) can address subsequent
			// in-dialog requests (PRACK). Only add for 18x/19x that
			// will carry a To-tag.
			if step.StatusCode >= 180 {
				res.AppendHeader(&sip.ContactHeader{
					Address: sip.Uri{
						Scheme:    "sip",
						User:      strings.ToLower(d.name),
						Host:      d.advHost,
						Port:      d.advPort,
						UriParams: d.contactURIParams(),
					},
				})
			}
		}
	}

	// Cluster 3 F4-r: advertise method + option-tag capabilities on
	// 2xx-to-INVITE so the offering side knows what this UAS supports
	// for subsequent in-dialog requests (REFER, NOTIFY, Replaces-bearing
	// INVITE). Cluster 2 will additively extend AdvertiseMethods with
	// PRACK/UPDATE and SupportedOptionTags with "100rel".
	if string(pt.req.Method) == "INVITE" && step.StatusCode >= 200 && step.StatusCode < 300 {
		if hv := allowHeaderValue(d.cfg.AdvertiseMethods); hv != "" {
			res.AppendHeader(sip.NewHeader("Allow", hv))
		}
		if hv := supportedHeaderValue(&d.cfg); hv != "" {
			res.AppendHeader(sip.NewHeader("Supported", hv))
		}
	}

	// Apply custom headers and structured body.
	if err := applyStepPayload(step, sdpBody,
		func(b []byte) { res.SetBody(b) },
		func(name, val string) { res.AppendHeader(sip.NewHeader(name, val)) },
		func(name, val string) {
			res.RemoveHeader(name)
			res.AppendHeader(sip.NewHeader(name, val))
		},
	); err != nil {
		return fmt.Errorf("diago %q: apply payload: %w", d.name, err)
	}

	// OfferState keys on the SDP actually on the wire, not on which
	// step annotation produced it: a multipart response can carry its
	// SDP from a file= part, and one carrying no SDP part at all must
	// not record an answer. The role still gates the transition, so a
	// non-SDP-role response with an SDP part stays inert.
	attachedSDP := sdpFromMessage(res.ContentType(), res.Body())
	if respDialog != nil && len(attachedSDP) > 0 &&
		(responseRole == SDPRoleOffer || responseRole == SDPRoleAnswer) {
		// Codex v2 BLOCKER 3 + v3 HIGH 1: transactional OfferState
		// snapshot on respDialog (branch-scoped). 2xx/reliable-1xx
		// pair the request CSeq so a later 4xx can roll back.
		var snapCSeq uint32
		if cseq := pt.req.CSeq(); cseq != nil {
			snapCSeq = cseq.SeqNo
		}
		respDialog.SnapshotOfferForTransaction(snapCSeq, string(pt.req.Method))
		respDialog.SetOfferState(nextOfferStateAfter(respDialog.OfferState(), responseRole, DirectionOutbound))
		// Codex v3 BLOCKER latch: outbound Answer closes the current
		// INVITE transaction's offer/answer cycle.
		if responseRole == SDPRoleAnswer {
			respDialog.SetInviteOACompleted(true)
		}
	}

	// Codex v5+v6 BLOCKER: post-applyStepPayload check for an
	// explicit SDP body on an INVITE 2xx / reliable 18x after the
	// early O/A cycle has closed — RFC 3261 §13.2.1 + RFC 3262 §5
	// forbid this. Honor explicit author intent (negative-test
	// path) but log the violation event so assertions can catch it.
	//
	// IMPORTANT (codex v6 BLOCKER): only check when responseRole
	// was None (auto-attach skipped). A canonical Answer flow has
	// responseRole=Answer + body auto-attached + OfferState
	// post-transition is OfferNone + inviteOACompleted just latched
	// to true — bodyForbidden(...) would return TRUE on the
	// post-transition state and fire a false-positive violation
	// for a perfectly valid 200/183 answer. The role-None gate
	// guarantees the body we're inspecting came from explicit
	// StructuredBody (the negative-test path), not from the
	// canonical answer attach.
	if respDialog != nil && responseRole == SDPRoleNone && len(attachedSDP) > 0 &&
		bodyForbidden(string(pt.req.Method), step.StatusCode, respDialog.OfferState(), respDialog.InviteOACompleted()) {
		respDialog.LogEvent(dialog.EventSdpRoleViolation)
		log.Printf("diago %q: outbound %d %s carries SDP body after early O/A closed — RFC 3261 §13.2.1 violation",
			d.name, step.StatusCode, pt.req.Method)
	}

	// Capture sent headers and body for assertion evaluation; an answer no
	// step sent is not what a step's assertions read.
	if step.Auto {
		latchSentSDP(c, res)
	} else {
		d.captureLastSent(c, nil, res)
	}

	c.mu.Lock()
	c.msgLog = append(c.msgLog, LoggedMessage{Direction: "outbound", Status: step.StatusCode, Auto: step.Auto})
	c.mu.Unlock()
	d.captureSIPMessage(captureDirectionOutbound, res)

	// Initial-INVITE acceptance preparation — must happen BEFORE
	// tx.Respond so that on loopback (where the ACK can arrive
	// before Respond returns) the OnAck handler finds BOTH the
	// routing entry AND the FSM already in PhaseAnswering. Without
	// this ordering, the early ACK would see PhaseRinging, the
	// EventAckReceived gate would drop the transition, and the
	// dialog would stick in Answering forever.
	//
	// A re-INVITE 2xx (PhaseUpdating) publishes only the routing, so an
	// answer in its ACK reaches the dialog and the exchange; its FSM
	// completion is SDP-driven, in the post-Respond block.
	var ackRoutingKey inviteAckKey
	var ackRoutingPublished bool
	var firedAnswerSent bool
	if respDialog != nil && !pt.overlap &&
		string(pt.req.Method) == "INVITE" &&
		step.StatusCode >= 200 && step.StatusCode < 300 {
		reinvite := respDialog.CurrentPhase() == dialog.PhaseUpdating
		// Capture the routing key first. The key includes the To-tag
		// actually sent on this 2xx (B6) — the branch tag when forking,
		// or sipgo's per-call uuid otherwise — so the matching ACK
		// (which echoes that To-tag) routes to the right branch. The
		// peer echoes this exact tag in the ACK's To header.
		sentToTag := ""
		if to := res.To(); to != nil {
			sentToTag, _ = to.Params.Get("tag")
		}
		if callID := pt.req.CallID(); callID != nil {
			if cseq := pt.req.CSeq(); cseq != nil {
				ackRoutingKey = inviteAckKey{
					callID:   callID.Value(),
					cseq:     cseq.SeqNo,
					localTag: sentToTag,
				}
				c.mu.Lock()
				c.inviteAckRouting[ackRoutingKey] = respDialog
				if step.Auto {
					if c.autoAcks == nil {
						c.autoAcks = map[inviteAckKey]bool{}
					}
					c.autoAcks[ackRoutingKey] = true
				}
				c.mu.Unlock()
				ackRoutingPublished = true
			}
		}
		if !reinvite {
			// Promote the answered branch: rebind the parent name to this
			// branch State so subsequent in-dialog requests build from it.
			// Use the transaction's originating dialog (pt.dialog), not
			// c.dialogs.ActiveName() — see the parent-resolution comment
			// in the @branch block above. No-op for non-forked /
			// branch-zero.
			if step.Branch != "" {
				c.dialogs.Promote(forkParentName(pt.dialog), respDialog.BranchTag)
			}
			// Fire EventAnswerSent BEFORE Respond. The transition is
			// semantically "we are about to send the 2xx", which
			// happens before the wire call regardless of how fast the
			// peer's ACK loops back.
			transitionOn(respDialog, dialog.EventAnswerSent)
			firedAnswerSent = true

			// UAS side mirror of UAC's captureDialogState on 2xx
			// receipt: flip Established so subsequent UAS-originated
			// in-dialog requests build via the in-dialog code path
			// (Call-ID/RemoteTag/RemoteURI/RouteSet were captured at
			// INVITE receipt; LocalTag was minted above).
			respDialog.SetEstablished(true)
		}
	}

	// The fork's offer must be what goes out before the ACK can answer
	// it, which on loopback may be before Respond returns.
	if offeredFromFork && !sameAudio(sdpBody, attachedSDP) {
		d.dropExchange(c, pt.dialog, cseqNo(pt.req), dialog.RoleUAS)
		offeredFromFork = false
	}
	// A 2xx offer is owed its answer by the ACK, which records it first.
	offerIn2xx := respDialog != nil && !pt.overlap && pt.req.Method == sip.INVITE &&
		step.StatusCode >= 200 && step.StatusCode < 300 && responseRole == SDPRoleOffer &&
		len(attachedSDP) > 0
	if offerIn2xx {
		respDialog.SetOfferIn2xx(cseqNo(pt.req))
	}

	// Cluster 3 M8: UAS-side subscription creation at 2xx-to-REFER
	// send. Subscription stays in AwaitingFirstNotify — RFC state
	// transitions are NOTIFY-driven (codex v1 BLOCKER).
	if string(pt.req.Method) == "REFER" && step.StatusCode >= 200 && step.StatusCode < 300 && pt.dialog != nil {
		var cseqNum uint32
		if cseq := pt.req.CSeq(); cseq != nil {
			cseqNum = cseq.SeqNo
		}
		pt.dialog.CreateSubscription("refer", cseqNum)
	}

	// Cluster 2 F2: UAS-side firstProvisional marker. Flips on first
	// 1xx response we send on this dialog. UPDATE acceptance in
	// early-dialog (RFC 3311 §5.1) is gated on this.
	if pt.dialog != nil && step.StatusCode >= 100 && step.StatusCode < 200 && !pt.dialog.HasFirstProvisional() {
		pt.dialog.SetFirstProvisional(true)
	}

	if err := d.awaitObservedFinals(ctx); err != nil {
		return err
	}
	err = pt.tx.Respond(res)
	if err != nil && offerIn2xx {
		respDialog.TakeOfferIn2xx(cseqNo(pt.req))
	}

	// Roll back the routing publication if Respond actually failed
	// (after the swallow logic below decides whether err counts).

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

	if err == nil && preview && len(attachedSDP) > 0 {
		d.initRTP(c) // early media flows from the preview on the wire
	}

	// Fire UAS-side FSM events on the dialog captured at request
	// receipt (pt.dialog) — Round 12. Only fire when wire
	// transmission was genuine (err == nil after the swallow logic
	// above): a failed Respond should not advance the dialog FSM.
	//
	// Cluster 1 FSM expansion: events are now phase-gated.
	//   - INVITE 2xx from PhaseRinging  → initial INVITE accept
	//     → EventAnswerSent → Answering (ACK then completes).
	//     Also: capture this dialog into inviteAckRouting so the
	//     subsequent OnAck callback can route EventAckReceived
	//     to it (codex v6 HIGH #2).
	//   - INVITE 2xx from PhaseUpdating + updatingDirection=UAS →
	//     re-INVITE accept → SDP-driven EventHeld or EventResumed.
	//   - INVITE 4xx-6xx from PhaseUpdating + updatingDirection=UAS
	//     → re-INVITE reject → EventReInviteRejected (restores
	//     preUpdatePhase). The updatingDirection gate distinguishes
	//     "rejecting the inbound that put me in Updating" from
	//     "sending 491 to a crossing inbound while my own outbound
	//     re-INVITE is in flight" (RFC 3261 §14.2 glare).
	//   - INVITE 487 outside PhaseUpdating → EventCancelConfirmed
	//     (terminal Cancelled); a 487 to a re-INVITE is a reject.
	//   - INVITE 4xx-6xx otherwise → EventErrorResponse.
	//   - BYE 2xx → EventByeOKSent.
	if err == nil && len(sdpBody) > 0 && sameAudio(sdpBody, attachedSDP) {
		d.noteWish(c, step)
	}

	// The received re-INVITE's exchange commits once its 2xx answer, built
	// from the fork, is on the wire; any other final drops it. An explicit
	// body that replaced the fork's answer is not it.
	if pt.req.Method == sip.INVITE && step.StatusCode >= 200 && !pt.overlap {
		switch {
		case err == nil && step.StatusCode < 300 && answeredFromFork && len(attachedSDP) > 0 && sameAudio(sdpBody, attachedSDP):
			d.commitAnswerSent(c, pt.dialog, cseqNo(pt.req), dialog.RoleUAS)
		case err == nil && step.StatusCode < 300 && offeredFromFork:
			// The ACK's answer settles it (OnAck).
		default:
			d.dropExchange(c, pt.dialog, cseqNo(pt.req), dialog.RoleUAS)
		}
	}

	// An overlapping re-INVITE's final is state-neutral whatever order
	// it and the owner's final go out in.
	if err == nil && respDialog != nil && !pt.overlap {
		method := string(pt.req.Method)
		phase := respDialog.CurrentPhase()
		updateDir := respDialog.UpdatingDirection()
		ownsUpdate := respDialog.OwnsUpdate(dialog.RoleUAS, cseqNo(pt.req))
		switch {
		case method == "INVITE" && step.StatusCode == 487 && phase != dialog.PhaseUpdating:
			transitionOn(respDialog, dialog.EventCancelConfirmed)
		case method == "INVITE" && step.StatusCode >= 200 && step.StatusCode < 300 && ownsUpdate:
			// Re-INVITE acceptance — SDP-driven completion. The answer
			// this side sent wins (RFC 3264), as on the UAC; a 2xx with no
			// SDP falls back to the re-INVITE's offer.
			d.endReInvite(c, pt.dialog, false)
			negotiated := attachedSDP
			if len(negotiated) == 0 {
				negotiated = sdpFromMessage(pt.req.ContentType(), pt.req.Body())
			}
			if directionIsHeld(negotiated) {
				transitionOn(respDialog, dialog.EventHeld)
			} else {
				transitionOn(respDialog, dialog.EventResumed)
			}
		case method == "INVITE" && step.StatusCode >= 200 && step.StatusCode < 300:
			// Initial INVITE acceptance. inviteAckRouting AND
			// EventAnswerSent were both already published BEFORE
			// tx.Respond to avoid the loopback
			// ACK-arrives-before-FSM-transitions race. Nothing more
			// to do here — the firedAnswerSent flag was set above.
			_ = firedAnswerSent
		case method == "INVITE" && step.StatusCode >= 300 && ownsUpdate:
			// Re-INVITE reject — restore preUpdatePhase, and the O/A
			// state from before its offer (RFC 3261 §14.1: a failed
			// re-INVITE leaves the session as it was).
			d.endReInvite(c, pt.dialog, true)
			transitionOn(respDialog, dialog.EventReInviteRejected)
		case method == "INVITE" && (step.StatusCode == 401 || step.StatusCode == 407) && phase != dialog.PhaseUpdating:
			// Challenging an initial INVITE forms no dialog; the peer's
			// credentialed retry arrives as a fresh initial INVITE.
			transitionOn(respDialog, dialog.EventChallenged)
			respDialog.ResetChallenged()
		case method == "INVITE" && step.StatusCode >= 300:
			// Initial INVITE reject, or 491 to crossing re-INVITE
			// (which is updatingDirection=UAC — gated out below).
			// 491 in the glare case correctly produces no FSM event
			// because the dialog's own outbound re-INVITE is still
			// in flight; phase stays Updating until that resolves.
			if phase != dialog.PhaseUpdating || updateDir != dialog.RoleUAC {
				transitionOn(respDialog, dialog.EventErrorResponse)
			}
		case method == "BYE" && step.StatusCode >= 200 && step.StatusCode < 300:
			transitionOn(respDialog, dialog.EventByeOKSent)
		}
	} else if err != nil && ackRoutingPublished {
		// Respond failed: roll back the routing publication so we
		// don't leak a stale entry that could later misroute an
		// ACK from a different transaction reusing the CSeq. The
		// FSM transition (firedAnswerSent → Answering) is NOT
		// rolled back — Answering with no incoming ACK will time
		// out via test/scenario deadline, surfacing the wire
		// failure cleanly. Reversing the phase is awkward because
		// the FSM doesn't have an Answering → Ringing edge, and
		// adding one purely for this rollback would muddy the
		// state machine.
		c.mu.Lock()
		delete(c.inviteAckRouting, ackRoutingKey)
		delete(c.autoAcks, ackRoutingKey)
		c.mu.Unlock()
	}

	// Close doneCh policy on final responses:
	//   - 2xx INVITE: close immediately — the tx transitions to Accepted
	//     and the ACK arrives on a SEPARATE in-dialog transaction; the
	//     INVITE server tx can be released.
	//   - 3xx-6xx (including 487): DO NOT close yet — the ACK to the
	//     non-2xx is part of the SAME INVITE transaction (FSM:
	//     Completed → Confirmed via server_input_ack). If we terminate
	//     prematurely, sipgo's TerminateGracefully runs and tx.done is
	//     closed before the ACK arrives — ackSend then logs "ACK missed".
	//     The Acks() drainer goroutine on this tx closes doneCh after
	//     the ACK lands.
	//   - Non-INVITE (BYE/etc.): close on any 2xx.
	if doneCh != nil {
		switch {
		case step.StatusCode >= 200 && step.StatusCode < 300:
			close(doneCh)
		case step.StatusCode >= 300 && string(pt.req.Method) != "INVITE":
			close(doneCh)
		}
	}

	return err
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
			c.msgLog = append(c.msgLog, LoggedMessage{Direction: "outbound", Status: 200})
			// sipgo's 200 never passes here: clear the last-sent state so a
			// sender-side assertion fails instead of reading an old message.
			c.lastSentHeaders = map[string]string{}
			c.lastSentBody = nil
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
// Cluster 2 BLOCKER 3 fix: Mermaid scenarios produce response steps with
// step.Method=="" (the "200 OK" label parses as status-only). Without a
// hint, this function falls through candidates and prefers INVITE — which
// mis-routes a 200-to-PRACK to a still-pending INVITE tx. Use the runner's
// CSeq-pairing stamp (Step.ExpectedCSeqMethod) as the first preference so
// .md scenarios route responses to the correct request method without the
// Go-only `Method: "PRACK"` workaround.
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

		if paired && len(c.inboundIn(pairedMethod, scope)) < wantSeen {
			// Not all arrived yet.
		} else if paired && c.pendingByOrdinal(pairedMethod, scope, step.ExpectedRequestOrdinal, &pt) {
			txKey, found = pairedMethod, true
		} else if len(c.pendingTx) == 1 {
			for k := range c.pendingTx {
				pt, found = c.topPendingTx(k)
				txKey = k
			}
		} else {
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

// Expect waits for an incoming SIP message matching the expected step. It
// drives the endpoint's current call; expectOn drives an explicit call.
func (d *Diago) Expect(ctx context.Context, step types.Step, timeout time.Duration) (types.Step, error) {
	return d.expectOn(ctx, d.currentCall, step, timeout)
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
		_ = claimed
		return result, nil
	}

	for {
		select {
		case msg := <-c.incoming:
			matched, stash, result := d.matchMsg(c, msg, step)
			if matched {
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
	if step.StatusCode > 0 && msg.response != nil {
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
		// side-effect-free. Precedence:
		//   1. CSeqOverride == "skip"  → no validation
		//   2. CSeqOverride != ""       → expect = CSeqOverride
		//   3. ExpectedCSeqMethod set   → expect = ExpectedCSeqMethod
		//   4. otherwise                → no validation
		expected := step.ExpectedCSeqMethod
		switch strings.ToLower(strings.TrimSpace(step.CSeqOverride)) {
		case "":
			// no override; fall through to inferred
		case "skip":
			expected = "" // validation disabled
		default:
			expected = step.CSeqOverride
		}
		if expected != "" {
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
		// Steps with no Dialog (direct-Diago integration tests or
		// pure single-dialog flows) skip this check — Round 8's
		// originating-dialog routing intentionally switches the
		// endpoint's active dialog between request send and
		// response receipt, so the active dialog cannot be used as
		// the scoping key. The runner stamps step.Dialog on
		// response steps when it has a meaningful dialog name to
		// use, which is the correct scoping signal.
		if !callIDMatchesStepDialog(c, msg.response, step.Dialog) {
			return false, true, types.Step{}
		}
		// Branch-tag discrimination (B2). When the step carries a
		// @branch label, the response must belong to that branch's
		// early dialog. The discriminator is the response's To-tag
		// (the peer's tag, distinct per fork). Tagless responses
		// (e.g. 100 Trying) cannot be a specific branch; retain.
		if step.Branch != "" {
			toTag := ""
			if to := msg.response.To(); to != nil {
				toTag, _ = to.Params.Get("tag")
			}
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
		// Cluster 2 BLOCKER 1 (codex v2-v7): RemoteSDP application
		// gated on msg.sdpRole — the role decision made in the
		// response goroutine handle() against respDialog at PRE-
		// transition time. Invalid+body must NOT be applied per
		// RFC 3264.
		//
		// Race-safe scope (codex v7 BLOCKER): apply RemoteSDP to
		// INVITE responses (1xx reliable + 2xx) ONLY when initRTP
		// has not yet armed MonitorBackground (c.rtpSess == nil).
		// After the dialog's first ACK, MonitorBackground holds a
		// reference to Raddr and a concurrent SetRemoteAddr races
		// the read inside diago-media. Pre-ACK responses (canonical
		// reliable-18x answer + 200-INVITE answer + delayed-offer
		// 2xx) are safe. UPDATE / PRACK 200 responses that arrive
		// post-ACK still skip RemoteSDP — cert wire visibility is
		// honored via captureLastReceived, but media-session
		// re-negotiation stays on the canonical INVITE lifecycle.
		if msg.response.StatusCode > 0 && c.mediaSession() != nil && msg.sdpRole != SDPRoleInvalid {
			cseqMethod := ""
			if cseq := msg.response.CSeq(); cseq != nil {
				cseqMethod = string(cseq.MethodName)
			}
			body := sdpFromMessage(msg.response.ContentType(), msg.response.Body())
			isInviteResponse := cseqMethod == "INVITE" &&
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
				// We offered: controlling agent, DTLS server.
				if err := d.applyRemoteSDP(c, body, true, true); err != nil {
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

	if msg.request != nil {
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
			// Cluster-5 #7 followup: delayed-offer flow answers ride
			// on the ACK. Latch as REMOTE sticky SDP so
			// RemoteNegotiatedSDP() surfaces the answer body on the
			// receiving side. Send side is already handled by
			// captureLastSent + hasSDPShape.
			if body := sdpFromMessage(msg.request.ContentType(), msg.request.Body()); len(body) > 0 {
				c.mu.Lock()
				c.negotiatedSDP = body
				c.mu.Unlock()
			}
			d.initRTP(c)
		}

		// Cluster 3 M10: dialog-scoped matching for inbound requests.
		// When the step carries step.Dialog (set by @dialog
		// annotation or runner-stamped on inherited steps), the
		// request's Call-ID must match that named dialog's Call-ID.
		// Steps without step.Dialog skip this check — same defensive
		// default as the response side.
		if !requestCallIDMatchesStepDialog(c, msg.request, step.Dialog) {
			return false, true, types.Step{}
		}

		// Branch-tag discrimination for requests (B3). The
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
			useFromTag := parentState != nil && parentState.CurrentRole() == dialog.RoleUAC
			var msgTag string
			if useFromTag {
				if from := msg.request.From(); from != nil {
					msgTag, _ = from.Params.Get("tag")
				}
			} else {
				if to := msg.request.To(); to != nil {
					msgTag, _ = to.Params.Get("tag")
				}
			}
			if msgTag == "" {
				return false, true, types.Step{}
			}
			if !c.dialogs.MatchOrBindBranch(parent, step.Branch, msgTag) {
				return false, true, types.Step{}
			}
		}

		if step.Type == types.StepTypeSend && method == step.Method {
			d.captureLastReceived(msg.request, nil)
			return true, false, types.Step{
				Method: method,
				Type:   types.StepTypeSend,
			}
		}

		// Also match requests when step.Method is set and no status code.
		if step.Method != "" && step.StatusCode == 0 && method == step.Method {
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

	return false, false, types.Step{}
}

// cseqMethodFromResponse extracts the method portion of the CSeq
// header per RFC 3261 §20.16. Returns "" if absent or malformed.
func cseqMethodFromResponse(resp *sip.Response) string {
	if resp == nil {
		return ""
	}
	hdr := resp.CSeq()
	if hdr == nil {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(hdr.MethodName.String()))
}

// callIDMatchesStepDialog returns true when the step does not carry
// an explicit dialog annotation (no scoping requested) OR the
// response's Call-ID matches that dialog's Call-ID. Returns false
// only when the step is explicitly scoped to a named dialog with a
// known Call-ID, and the response's Call-ID differs.
//
// Defensive defaults — if the response has no Call-ID header, if the
// dialog manager is uninitialized, or if the named dialog is unknown
// to this endpoint — the function returns true (let matchMsg fall
// through). The intent is to scope ONLY when the scenario explicitly
// asks for it.
func callIDMatchesStepDialog(c *call, resp *sip.Response, dialogName string) bool {
	if dialogName == "" || resp == nil || c.dialogs == nil {
		return true
	}
	ds := c.dialogs.Get(dialogName)
	if ds == nil {
		return true
	}
	callID := ds.Identity().CallID
	if callID == "" {
		return true
	}
	hdr := resp.CallID()
	if hdr == nil {
		return true
	}
	return hdr.Value() == callID
}

// requestCallIDMatchesStepDialog is the request-side mirror of
// callIDMatchesStepDialog. Cluster 3 M10 — without request-side
// dialog discrimination, concurrent consultative-transfer legs on
// one endpoint would race over which inbound REFER / NOTIFY /
// INVITE-with-Replaces claims which pending Expect (codex v2 HIGH).
//
// Same defensive default as the response variant: returns true when
// the step has no Dialog scoping, when the dialog manager is unset,
// or when the named dialog is unknown — scope ONLY when the scenario
// explicitly asks for it.
func requestCallIDMatchesStepDialog(c *call, req *sip.Request, dialogName string) bool {
	if dialogName == "" || req == nil || c.dialogs == nil {
		return true
	}
	ds := c.dialogs.Get(dialogName)
	if ds == nil {
		return true
	}
	callID := ds.Identity().CallID
	if callID == "" {
		return true
	}
	hdr := req.CallID()
	if hdr == nil {
		return true
	}
	return hdr.Value() == callID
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

// initRTP creates the RTPSession, reader, and writer after SDP exchange
// is complete (i.e., after ACK). It is safe to call multiple times; only
// the first call with a valid remote address has effect.
func (d *Diago) initRTP(c *call) {
	c.media.do(func() {
		v := *c.media.load()
		if v.sess == nil || v.sess.Raddr.IP == nil {
			return
		}
		if v.rtp != nil {
			return // already initialized
		}
		// A WebRTC leg arms RTP from its handshake goroutine: reading the RTP
		// conn before the DTLS flights completed would consume them.
		if c.webrtc != nil && !c.webrtc.handshakeDone() {
			return
		}
		v.rtp = media.NewRTPSession(v.sess)

		// The reader and writer ride a stable path: an observer installed
		// later swaps into it instead of rebuilding them.
		codec := media.CodecAudioFromSession(v.sess)
		c.mu.Lock()
		obs := d.buildRTPObserverLocked()
		c.mu.Unlock()
		v.path = &rtpPath{rtp: v.rtp, obs: obs, stalePT: -1}
		v.reader = media.NewRTPPacketReader(v.path, codec)
		v.writer = media.NewRTPPacketWriter(v.path, codec)

		// Diago always owns the rtpSess RTCP callback registration so the
		// internal capture hook fires alongside any external handler
		// installed via SetRTCPHandlers. Registered AFTER NewRTPSession so
		// the pion writer goroutine sees the dispatcher from its first
		// emission.
		disp := &rtcpDispatcher{d: d, c: c}
		v.rtp.OnReadRTCP(func(pkt rtcp.Packet, _ media.RTPReadStats) {
			disp.onRead(pkt)
		})
		v.rtp.OnWriteRTCP(func(pkt rtcp.Packet, _ media.RTPWriteStats) {
			disp.onWrite(pkt)
		})

		_ = v.rtp.MonitorBackground()
		c.media.publish(v)

		// Cluster 5 #5: start the comfort-noise generator if enabled. It
		// loads the RTP session per emit and takes the call's sendMu, the
		// write-serialization mutex shared with PlayAudio.
		c.mu.Lock()
		d.startCNLoopLocked(d.ctx)
		c.mu.Unlock()
	})
}

// buildRTPObserverLocked returns the composite RTPObserver that
// dispatches to the user-supplied observer slot AND the internal
// capture observer (when a capture writer is set). Returns nil when
// neither slot is populated, signalling initRTP / SetRTPObserver to
// bypass the wrapping path.
//
// Caller must hold c.mu.
func (d *Diago) buildRTPObserverLocked() RTPObserver {
	var observers fanoutRTPObserver
	if d.observer != nil {
		observers = append(observers, d.observer)
	}
	if d.captureWriter.Load() != nil {
		observers = append(observers, &captureRTPObserver{d: d})
	}
	switch len(observers) {
	case 0:
		return nil
	case 1:
		return observers[0]
	default:
		return observers
	}
}

// SetRTPObserver installs an observer that is notified for every RTP packet
// read or written. If the RTP session is already initialized, rebuilds the
// reader/writer pair to wrap (or unwrap) the observer. Pass nil to remove.
//
// The capture observer (set via SetCapture) is independent of this slot —
// both fire in parallel when both are configured.
func (d *Diago) SetRTPObserver(obs RTPObserver) {
	// buildRTPObserverLocked and initRTP touch d.observer and the current
	// call's RTP handles under the call lock; match that here so the observer
	// slot and the reader/writer rebuild are consistent with initRTP.
	//
	// FOLLOW-UP (per-call media isolation): d.observer, the CN lifecycle
	// (d.cnDone), and the RTCP handlers are endpoint-singleton slots keyed to
	// currentCall. Under concurrent SAMPLED media they are guarded by
	// per-call locks that differ per OpenCall session, so they can race. The
	// signaling-only benchmark never exercises them (media stripped, SendCN
	// off). The correct fix is moving these slots into the call — deferred to
	// the media-isolation cycle, not patched piecemeal here.
	c := d.currentCall
	c.mu.Lock()
	d.observer = obs
	c.mu.Unlock()
	d.refreshObserver(c)
}

// refreshObserver installs the current observer composite on the call's
// packet path, when RTP is armed. Built on the owner, so overlapping
// updates end on the latest slots rather than whichever finished last.
func (d *Diago) refreshObserver(c *call) {
	c.media.do(func() {
		p := c.media.load().path
		if p == nil {
			return
		}
		c.mu.Lock()
		obs := d.buildRTPObserverLocked()
		c.mu.Unlock()
		p.setObserver(obs)
	})
}

// RTPSession returns the underlying *media.RTPSession for RTCP hook
// registration. Returns nil if RTP is not yet initialized.
func (d *Diago) RTPSession() *media.RTPSession { return d.currentCall.media.load().rtp }

// RTPReady returns true if the RTP session has been initialized (post-ACK).
func (d *Diago) RTPReady() bool { return d.currentCall.media.load().writer != nil }

// PlayAudio reads a WAV file and sends it as RTP packets using G.711 ulaw
// encoding. It blocks until the file is fully played or the context is cancelled.
//
// Holds the call's sendMu across the entire play loop (cluster 5 #5). When CN
// generation is enabled, this starves the CN goroutine for the duration
// of playback — guaranteeing no CN packet interleaves an audio frame.
func (d *Diago) PlayAudio(ctx context.Context, file string) error {
	return d.playAudio(ctx, d.currentCall, file)
}

// NegotiatedCodec implements Endpoint.
func (d *Diago) NegotiatedCodec() string { return negotiatedCodec(d.currentCall) }

// RecordAudio starts recording incoming RTP to a WAV file. The recording runs
// in a background goroutine and must be stopped with StopRecording.
func (d *Diago) RecordAudio(ctx context.Context, file string) error {
	if err := d.awaitWebRTC(ctx, d.currentCall); err != nil {
		return err
	}
	return d.recordAudio(ctx, d.currentCall, file)
}

// recordAudio starts recording c's received RTP to file.
func (d *Diago) recordAudio(ctx context.Context, c *call, file string) error {
	v := c.media.load()
	switch {
	case v.err != nil:
		return v.err
	case v.sess == nil:
		return fmt.Errorf("diago %q: %w", d.name, ErrMediaDisabled)
	case v.path == nil:
		return fmt.Errorf("diago %q: %w", d.name, ErrRTPNotInitialized)
	}
	cancel, err := startRecordRTP(ctx, file, v.path, v.sess)
	if err != nil {
		return err
	}
	c.recordCancel = cancel
	c.recordFile = file
	return nil
}

// StopRecording stops an active recording, finalizes the WAV file, and returns
// the output file path.
func (d *Diago) StopRecording() (string, error) {
	if d.currentCall.recordCancel != nil {
		d.currentCall.recordCancel()
		d.currentCall.recordCancel = nil
	}
	return d.currentCall.recordFile, nil
}

// Stop shuts down the SIP endpoint and cleans up media resources.
func (d *Diago) Stop() error {
	// Per-call teardown state under the call lock (a late inbound ACK/BYE may
	// still touch these under currentCall.mu concurrently with Stop).
	d.currentCall.mu.Lock()
	// Drain inviteAckRouting so the endpoint does not retain
	// references to dialog states for ACKs that will never arrive
	// (transport failure, test timeout, peer never sends ACK). Per
	// codex v6 review — keeps the map bounded across endpoint
	// lifetimes.
	d.currentCall.inviteAckRouting = nil
	d.currentCall.mu.Unlock()

	// Endpoint-shared teardown handles under d.mu.
	d.mu.Lock()
	cnDone := d.cnDone
	cancelFn := d.cancel
	d.mu.Unlock()

	// Cancel the endpoint context BEFORE closing the RTP session so
	// background goroutines (CN generator from cluster 5 #5,
	// ListenAndServe) unblock and stop writing into resources we're
	// about to tear down. The CN goroutine selects on ctx.Done; on
	// cancel it returns and closes cnDone, after which it's safe to
	// close the underlying RTP session.
	if cancelFn != nil {
		cancelFn()
	}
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
	// Close the UserAgent, which is what actually releases the transport
	// layer and every connection it accepted. sipgo's Server.Close() is a
	// no-op (server.go: `return nil`) and cancelling the server context only
	// closes the LISTENER — accepted connections belong to ua.tp and survive
	// both. Without this, a peer that pools its TCP connections (OpenSIPS
	// does, for tcp_connection_lifetime) never sees a FIN, believes the
	// connection is still good, and reuses it for the next scenario. Its
	// request then lands in a socket whose endpoint is gone and the scenario
	// times out with no new connection attempt at all — which is why this
	// looked like a lost INVITE rather than a closed peer.
	//
	// This logs one `WARN TCP ref went negative ... ref=-1` per teardown, and
	// that is expected — do not go looking for a leak. Two teardown paths reach
	// the same connection: the context cancel above unwinds the serve loops,
	// which TryClose() their connections, and ua.Close() hard-closes them.
	// TCPConnection.Close() sets refcount to 0, so whichever TryClose() arrives
	// afterwards decrements to -1. sipgo's ref<0 branch
	// (sip/transport_tcp.go:260) warns and returns WITHOUT touching the fd, so
	// the socket is closed exactly once. Silencing it would mean reordering this
	// teardown to give the connections a single owner — but the cancel also
	// stops the comfort-noise generator and the ListenAndServe goroutine, so
	// that is a real change to proven-working teardown in exchange for one
	// cosmetic log line.
	if d.ua != nil {
		_ = d.ua.Close()
	}
	// Wait for the ListenAndServe goroutine to actually return.
	// sipgo closes the UDP socket on ctx-done, but the close + pool
	// cleanup are async. Callers (especially integration tests that
	// immediately rebind the same port range) must synchronize on
	// "socket truly released" — without this, the next Diago.Start
	// can hit EADDRINUSE.
	if d.listenDone != nil {
		<-d.listenDone
	}
	return nil
}

// SetDialog switches the active dialog by name (creates if new).
func (d *Diago) SetDialog(name string) {
	d.currentCall.dialogs.Set(name)
}

// DialogManager returns the dialog manager for variable resolution.
func (d *Diago) DialogManager() *dialog.Manager {
	return d.currentCall.dialogs
}

// MessageLog returns all messages seen by this endpoint.
func (d *Diago) MessageLog() []LoggedMessage {
	d.currentCall.mu.Lock()
	defer d.currentCall.mu.Unlock()
	out := make([]LoggedMessage, len(d.currentCall.msgLog))
	copy(out, d.currentCall.msgLog)
	return out
}

// MarkConsumed marks the i-th message in the log as consumed by a test step.
func (d *Diago) MarkConsumed(index int) {
	d.currentCall.mu.Lock()
	defer d.currentCall.mu.Unlock()
	if index >= 0 && index < len(d.currentCall.msgLog) {
		d.currentCall.msgLog[index].Consumed = true
	}
}

// LastReceivedHeaders returns a defensive copy of the headers from the last
// received SIP message. Callers may iterate or mutate without racing the
// next captureLastReceived.
func (d *Diago) LastReceivedHeaders() map[string]string {
	d.currentCall.mu.Lock()
	defer d.currentCall.mu.Unlock()
	return maps.Clone(d.currentCall.lastHeaders)
}

// LastReceivedBody returns a defensive copy of the body from the last
// received SIP message. bytes.Clone(nil) returns nil, preserving the
// "no body" signal for ACKs and bodyless requests.
func (d *Diago) LastReceivedBody() []byte {
	d.currentCall.mu.Lock()
	defer d.currentCall.mu.Unlock()
	return bytes.Clone(d.currentCall.lastBody)
}

// captureLastReceived extracts all headers and body from a received SIP
// message for assertion evaluation, attributing them to the call that owns the
// message's Call-ID (currentCall fallback in the 1:1 functional path).
func (d *Diago) captureLastReceived(req *sip.Request, res *sip.Response) {
	var callID string
	if res != nil {
		if h := res.CallID(); h != nil {
			callID = h.Value()
		}
	}
	if req != nil {
		if h := req.CallID(); h != nil {
			callID = h.Value()
		}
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
	var hdrs map[string]string
	var body []byte
	if res != nil {
		hdrs, body = messageHeaders(res.Headers()), res.Body()
	}
	if req != nil {
		hdrs, body = messageHeaders(req.Headers()), req.Body()
	}
	if hdrs == nil {
		hdrs = map[string]string{}
	}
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
	}
	c.mu.Unlock()
	d.registerCall(callID, c)
}

// LastSentHeaders returns a defensive copy of the headers from the last
// sent SIP message. Callers may iterate or mutate without racing the next
// captureLastSent.
func (d *Diago) LastSentHeaders() map[string]string {
	d.currentCall.mu.Lock()
	defer d.currentCall.mu.Unlock()
	return maps.Clone(d.currentCall.lastSentHeaders)
}

// LastSentBody returns a defensive copy of the body from the last sent
// SIP message. bytes.Clone(nil) returns nil, preserving the "no body" signal.
func (d *Diago) LastSentBody() []byte {
	d.currentCall.mu.Lock()
	defer d.currentCall.mu.Unlock()
	return bytes.Clone(d.currentCall.lastSentBody)
}

// NegotiatedSDP returns a defensive copy of the REMOTE-side SDP body
// from the most recent SDP exchange. Alias of RemoteNegotiatedSDP()
// for back-compat.
func (d *Diago) NegotiatedSDP() []byte {
	d.currentCall.mu.Lock()
	defer d.currentCall.mu.Unlock()
	return bytes.Clone(d.currentCall.negotiatedSDP)
}

// LocalNegotiatedSDP returns the sticky LOCAL-side SDP body — the
// content of the most recent SDP-bearing message this endpoint SENT.
// Cluster-5 #7 followup.
func (d *Diago) LocalNegotiatedSDP() []byte {
	d.currentCall.mu.Lock()
	defer d.currentCall.mu.Unlock()
	return bytes.Clone(d.currentCall.localNegotiatedSDP)
}

// RemoteNegotiatedSDP returns the sticky REMOTE-side SDP body — the
// content of the most recent SDP-bearing message this endpoint
// RECEIVED. Equivalent to NegotiatedSDP() with explicit direction.
func (d *Diago) RemoteNegotiatedSDP() []byte {
	d.currentCall.mu.Lock()
	defer d.currentCall.mu.Unlock()
	return bytes.Clone(d.currentCall.negotiatedSDP)
}

// LastReceivedTransport returns a shallow copy of the TLS state of the
// connection the current call's last message arrived on.
func (d *Diago) LastReceivedTransport() TransportContext { return d.transportOf(d.currentCall, false) }

// LastSentTransport returns a shallow copy of the TLS state of the
// connection the current call's last message left on.
func (d *Diago) LastSentTransport() TransportContext { return d.transportOf(d.currentCall, true) }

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

// captureLastSent extracts all headers and body from a sent SIP message
// for assertion evaluation.
func (d *Diago) captureLastSent(c *call, req *sip.Request, res *sip.Response) {
	var hdrs map[string]string
	var body []byte
	if res != nil {
		hdrs, body = messageHeaders(res.Headers()), res.Body()
	}
	if req != nil {
		hdrs, body = messageHeaders(req.Headers()), req.Body()
	}
	if hdrs == nil {
		hdrs = map[string]string{}
	}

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
	}
	// Sticky LOCAL SDP: latch when the sent body carries an SDP payload.
	// RFC 4566 §5: SDP MUST begin with `v=0` on its own line — a body
	// starting with that prefix is treated as SDP. Non-SDP sends
	// (ACK with no body, in-dialog REFER, etc.) leave the field
	// unchanged so downstream inspection (e.g. rtcp_mux_negotiated)
	// keeps seeing the actual O/A body.
	ct, _ := assertpkg.HeaderValue(hdrs, "Content-Type")
	if sdp := sdpFromBody(ct, body); len(sdp) > 0 {
		owner := inboundReq{}
		if req != nil && req.Method == sip.INVITE {
			owner = sentOfferKey(req)
			if c.sentOffers == nil {
				c.sentOffers = map[inboundReq]sentOffer{}
			}
			c.sentOffers[owner] = sentOffer{before: c.localNegotiatedSDP, beforeOwner: c.localOwner}
		}
		c.localNegotiatedSDP, c.localOwner = sdp, owner
	}
	c.mu.Unlock()
}

// sentOffer is the local SDP, and the INVITE that owned it, before an
// INVITE offered.
type sentOffer struct {
	before      []byte
	beforeOwner inboundReq
}

// sentOfferKey identifies an INVITE's offer: Call-ID, CSeq and the To-tag,
// which tells forked branches (one Call-ID and CSeq counter) apart.
func sentOfferKey(req *sip.Request) inboundReq {
	tag := ""
	if to := req.To(); to != nil {
		tag, _ = to.Params.Get("tag")
	}
	return inboundReq{callID: msgCallID(req), cseq: cseqNo(req), dialog: tag}
}

// settleOfferSDP keeps req's offer on a final that completed its
// offer/answer, else rolls the local SDP back if that offer still owns it.
// An unanswered 2xx to an initial INVITE waits: another fork may answer.
func (c *call) settleOfferSDP(req *sip.Request, status int, completed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := sentOfferKey(req)
	o, ok := c.sentOffers[key]
	if !ok {
		return
	}
	success := status >= 200 && status < 300
	if success && !completed && key.dialog == "" {
		return
	}
	delete(c.sentOffers, key)
	if success && completed {
		return
	}
	if c.localOwner == key {
		c.localNegotiatedSDP, c.localOwner = o.before, o.beforeOwner
	}
	// Later offers that would fall back to this one fall back further.
	for k, other := range c.sentOffers {
		if other.beforeOwner == key {
			other.before, other.beforeOwner = o.before, o.beforeOwner
			c.sentOffers[k] = other
		}
	}
}

// hasSDPShape returns true when body starts with an SDP v-line
// (`v=0\r\n` or `v=0\n`). Cheaper than a full parse and sufficient
// for latching the sticky-SDP fields.
func hasSDPShape(body []byte) bool {
	return len(body) >= 4 &&
		body[0] == 'v' && body[1] == '=' && body[2] == '0' &&
		(body[3] == '\r' || body[3] == '\n')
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

// resolveBodyContent returns the body content from a BodyConfig, loading from
// file if Content is empty and File is set.
// bodyParts returns a step's multipart construction, or nil.
func bodyParts(step types.Step) []types.BodyPart {
	if step.StructuredBody == nil {
		return nil
	}
	return step.StructuredBody.Parts
}

// hasGeneratedPart reports whether a multipart construction includes the
// part filled with the endpoint's runtime SDP.
func hasGeneratedPart(parts []types.BodyPart) bool {
	for _, p := range parts {
		if p.Generated {
			return true
		}
	}
	return false
}

// contentTypeValue renders an optional Content-Type header, empty when absent.
func contentTypeValue(h *sip.ContentTypeHeader) string {
	if h == nil {
		return ""
	}
	return h.Value()
}

// sdpFromBody returns the SDP a message body carries, descending into a
// multipart body's single application/sdp part. The shape check still
// applies afterwards, so a bodyless-typed payload cannot be read as an
// offer just because it arrived without a Content-Type.
func sdpFromBody(contentType string, body []byte) []byte {
	sdp := sipmime.SDPFromBody(contentType, body)
	if !hasSDPShape(sdp) {
		return nil
	}
	return sdp
}

// sdpFromMessage is sdpFromBody against a sipgo message's Content-Type.
func sdpFromMessage(ct *sip.ContentTypeHeader, body []byte) []byte {
	return sdpFromBody(contentTypeValue(ct), body)
}

// buildMultipartBody assembles a step's parts, filling the generated
// part from generatedSDP.
func buildMultipartBody(parts []types.BodyPart, generatedSDP []byte) ([]byte, string, error) {
	out := make([]sipmime.Part, 0, len(parts))
	for _, p := range parts {
		mp := sipmime.Part{
			ContentType: p.ContentType,
			CID:         p.CID,
			Disposition: p.Disposition,
		}
		switch {
		case p.Generated:
			if len(generatedSDP) == 0 {
				return nil, "", fmt.Errorf("body part %q is marked generated but no SDP was produced for this step", p.ContentType)
			}
			mp.Content = generatedSDP
		case p.File != "":
			data, err := os.ReadFile(p.File)
			if err != nil {
				return nil, "", fmt.Errorf("read body part file %s: %w", p.File, err)
			}
			mp.Content = data
		default:
			mp.Content = []byte(p.Content)
		}
		out = append(out, mp)
	}
	return sipmime.Assemble(out)
}

func resolveBodyContent(sb *types.BodyConfig) (string, error) {
	if sb == nil {
		return "", nil
	}
	if sb.Content != "" {
		return sb.Content, nil
	}
	if sb.File != "" {
		data, err := os.ReadFile(sb.File)
		if err != nil {
			return "", fmt.Errorf("read body file %s: %w", sb.File, err)
		}
		return string(data), nil
	}
	return "", nil
}

// applyStepPayload applies custom headers and structured body from a step to
// a SIP message. It deduplicates the logic shared between sendRequest and
// sendResponse.
//
// NOTE: SDP overrides (step.SDP) are NOT applied here. They are applied at
// the SDP generation site in sendRequest/sendResponse, where we KNOW the body
// is SDP because we just generated it. This avoids content-sniffing bugs where
// any body starting with "v=" would be incorrectly rewritten.
//
// Content-Type uses replaceHeader (upsert) because diago has already attached
// a default Content-Type for INVITE bodies; appending again produces a
// duplicate header that strict parsers (FreeSWITCH) reject as 400.
func applyStepPayload(step types.Step, generatedSDP []byte, setBody func([]byte), appendHeader, replaceHeader func(string, string)) error {
	// Apply custom headers (skip pseudo-headers).
	for name, value := range step.Headers {
		if name == "From-User" || name == "From-Host" || name == "From-Display" || name == "To-User" {
			continue
		}
		appendHeader(name, value)
	}

	// Multipart construction replaces the whole body, so it takes
	// precedence over the flat forms (validate rejects both together).
	if parts := bodyParts(step); len(parts) > 0 {
		body, contentType, err := buildMultipartBody(parts, generatedSDP)
		if err != nil {
			return err
		}
		setBody(body)
		replaceHeader("Content-Type", contentType)
		return nil
	}

	// Apply plain body from step if present.
	if step.Body != "" {
		setBody([]byte(step.Body))
	}

	// Apply structured body (file or inline).
	if step.StructuredBody != nil {
		content, err := resolveBodyContent(step.StructuredBody)
		if err != nil {
			return err
		}
		if content != "" {
			setBody([]byte(content))
			if step.StructuredBody.ContentType != "" {
				replaceHeader("Content-Type", step.StructuredBody.ContentType)
			}
		}
	}

	return nil
}

// applySDP modifies raw SDP bytes based on step-level SDPConfig overrides.
// It handles direction, crypto, rtcp-mux, and codec filtering.
func applySDP(sdp []byte, cfg *types.SDPConfig) []byte {
	if cfg == nil {
		return sdp
	}
	lines := strings.Split(string(sdp), "\r\n")
	var result []string

	for _, line := range lines {
		// Strip existing direction attributes when a replacement is specified.
		if cfg.Direction != "" {
			if line == "a=sendrecv" || line == "a=recvonly" || line == "a=sendonly" || line == "a=inactive" {
				continue
			}
		}
		// @sdp.crypto replaces the suite in existing crypto lines, preserving key material.
		// If no crypto line exists, this is a no-op (crypto must be configured at participant level).
		if cfg.Crypto != "" && strings.HasPrefix(line, "a=crypto:") {
			parts := strings.SplitN(line, " ", 3) // ["a=crypto:1", "OLD_SUITE", "inline:key"]
			if len(parts) >= 3 {
				line = parts[0] + " " + cfg.Crypto + " " + parts[2]
			} else if len(parts) == 2 {
				line = parts[0] + " " + cfg.Crypto
			}
		}
		// Remove rtcp-mux if we're setting it to false.
		if cfg.RTCPMux != nil && !*cfg.RTCPMux && line == "a=rtcp-mux" {
			continue
		}
		result = append(result, line)
	}

	// Find insertion point (after last a= or m= line).
	insertIdx := len(result) - 1
	for i := len(result) - 1; i >= 0; i-- {
		if strings.HasPrefix(result[i], "a=") || strings.HasPrefix(result[i], "m=") {
			insertIdx = i + 1
			break
		}
	}

	var toInsert []string

	// Add direction.
	if cfg.Direction != "" {
		toInsert = append(toInsert, "a="+cfg.Direction)
	}

	if cfg.RTCPMux != nil && *cfg.RTCPMux && !slices.Contains(result, "a=rtcp-mux") {
		toInsert = append(toInsert, "a=rtcp-mux")
	}

	if len(toInsert) > 0 {
		newResult := make([]string, 0, len(result)+len(toInsert))
		newResult = append(newResult, result[:insertIdx]...)
		newResult = append(newResult, toInsert...)
		newResult = append(newResult, result[insertIdx:]...)
		result = newResult
	}

	// Codec filtering: if Codecs specified, filter m= line and rtpmap entries.
	if len(cfg.Codecs) > 0 {
		result = filterCodecs(result, cfg.Codecs)
	}

	return []byte(strings.Join(result, "\r\n"))
}

// filterCodecs removes codecs not in the allowed list from SDP lines.
func filterCodecs(lines []string, allowed []string) []string {
	// Build a set of allowed codec names (case-insensitive).
	allowedSet := make(map[string]bool)
	for _, c := range allowed {
		allowedSet[strings.ToUpper(c)] = true
	}

	// First pass: find which payload types correspond to allowed codecs.
	ptSet := make(map[string]bool)
	for _, line := range lines {
		if strings.HasPrefix(line, "a=rtpmap:") {
			// "a=rtpmap:0 PCMU/8000"
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				pt := strings.TrimPrefix(parts[0], "a=rtpmap:")
				codecName := strings.Split(parts[1], "/")[0]
				if allowedSet[strings.ToUpper(codecName)] {
					ptSet[pt] = true
				}
			}
		}
	}

	// Second pass: filter.
	var result []string
	for _, line := range lines {
		if strings.HasPrefix(line, "m=audio") {
			// Rebuild m= line with only allowed PTs.
			parts := strings.Fields(line)
			if len(parts) >= 4 {
				newParts := parts[:3] // m=audio PORT PROFILE
				for _, pt := range parts[3:] {
					if ptSet[pt] {
						newParts = append(newParts, pt)
					}
				}
				result = append(result, strings.Join(newParts, " "))
				continue
			}
		}
		if strings.HasPrefix(line, "a=rtpmap:") {
			parts := strings.Fields(line)
			if len(parts) >= 1 {
				pt := strings.TrimPrefix(parts[0], "a=rtpmap:")
				if !ptSet[pt] {
					continue // drop this rtpmap
				}
			}
		}
		if strings.HasPrefix(line, "a=fmtp:") {
			// "a=fmtp:101 0-15" — extract PT
			parts := strings.SplitN(strings.TrimPrefix(line, "a=fmtp:"), " ", 2)
			if len(parts) >= 1 && !ptSet[parts[0]] {
				continue // drop fmtp for removed PT
			}
		}
		if strings.HasPrefix(line, "a=rtcp-fb:") {
			// "a=rtcp-fb:96 nack" — extract PT
			parts := strings.SplitN(strings.TrimPrefix(line, "a=rtcp-fb:"), " ", 2)
			if len(parts) >= 1 && parts[0] != "*" && !ptSet[parts[0]] {
				continue // drop rtcp-fb for removed PT (but keep * wildcard)
			}
		}
		result = append(result, line)
	}

	return result
}

// reasonPhrase returns a standard SIP reason phrase for a status code.
func reasonPhrase(code int) string {
	switch code {
	case 100:
		return "Trying"
	case 180:
		return "Ringing"
	case 183:
		return "Session Progress"
	case 200:
		return "OK"
	case 400:
		return "Bad Request"
	case 401:
		return "Unauthorized"
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 408:
		return "Request Timeout"
	case 480:
		return "Temporarily Unavailable"
	case 486:
		return "Busy Here"
	case 487:
		return "Request Terminated"
	case 488:
		return "Not Acceptable Here"
	case 500:
		return "Server Internal Error"
	case 503:
		return "Service Unavailable"
	case 603:
		return "Decline"
	default:
		return "Unknown"
	}
}

// srtpAlgFromString maps an SRTP algorithm name to pion/srtp ProtectionProfile.
// sdesSuite is the participant's SDES suite, AES_CM_128_HMAC_SHA1_80 by
// default.
func (d *Diago) sdesSuite() string {
	if d.cfg.SRTPCrypto == "" {
		return "AES_CM_128_HMAC_SHA1_80"
	}
	return d.cfg.SRTPCrypto
}

// remoteSDP applies a remote audio description to sess.
func remoteSDP(sess *media.MediaSession, audio []byte) error {
	return sess.RemoteSDP(sdesKeysForDiago(audio))
}

func srtpAlgFromString(alg string) uint16 {
	switch alg {
	case "AES_CM_128_HMAC_SHA1_80":
		return uint16(srtp.ProtectionProfileAes128CmHmacSha1_80)
	case "AES_CM_128_HMAC_SHA1_32":
		return uint16(srtp.ProtectionProfileAes128CmHmacSha1_32)
	case "AES_CM_256_HMAC_SHA1_80":
		return uint16(srtp.ProtectionProfileAes256CmHmacSha1_80)
	case "AEAD_AES_128_GCM":
		return uint16(srtp.ProtectionProfileAeadAes128Gcm)
	case "AEAD_AES_256_GCM":
		return uint16(srtp.ProtectionProfileAeadAes256Gcm)
	default:
		return uint16(srtp.ProtectionProfileAes128CmHmacSha1_80)
	}
}

// certCache memoizes self-signed certs per host. RSA-2048 generation costs
// ~50ms per cert; benchmark mode that spins up many endpoints on the same
// host would otherwise pay that cost for every endpoint. Caching keys on
// the host string because the cert embeds host in its SubjectAltName.
// RSA stays as the key type (vs cheaper ECDSA) to preserve wolfSSL
// compatibility with the opensips DUT — see commit c2e04c4.
//
// Concurrency: reads are lock-free via sync.Map. Misses are deduplicated
// per-host via singleflight, so N goroutines simultaneously starting N
// endpoints for the SAME host produce exactly one RSA generation. Distinct
// hosts generate in parallel.
//
// Cache invalidation: there is none. Certs carry a 24h NotAfter, but the
// cache hands out the same cert until process exit. For typical test runs
// (seconds to minutes) this is invisible. For long-lived benchmark
// processes running past 24h, the cert expires while still cached and
// inbound TLS handshakes will start failing. Restart the process if this
// matters; runtime refresh is out of scope here.
var (
	certCache      sync.Map // host -> tls.Certificate
	certCacheGroup singleflight.Group
)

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

// isSecureTransport reports whether the transport runs over TLS: tls, or wss
// (SIP over secure WebSocket, RFC 7118).
func isSecureTransport(transport string) bool {
	return transport == types.TransportTLS || transport == types.TransportWSS
}

// serve runs the SIP listener for the transport until ctx ends and closes
// listenDone. TLS and wss listeners take the inbound TLS config; sipgo names
// the wss listener "ws" plus that config.
func (d *Diago) serve(ctx context.Context, transport, bind string) {
	defer close(d.listenDone)
	var err error
	switch {
	case transport == types.TransportWSS:
		err = d.server.ListenAndServeTLS(ctx, types.TransportWS, bind, d.inboundTLSConfig)
	case isSecureTransport(transport):
		err = d.server.ListenAndServeTLS(ctx, types.TransportTCP, bind, d.inboundTLSConfig)
	default:
		err = d.server.ListenAndServe(ctx, transport, bind)
	}
	if err != nil && ctx.Err() == nil {
		log.Printf("diago %q: %s listener: %v", d.name, transport, err)
	}
}

// newPlainMediaSession builds a plain RTP session, muxed for rtcp_mux=true.
func (d *Diago) newPlainMediaSession() (*media.MediaSession, *rtpTransport, error) {
	var profile srtp.ProtectionProfile
	if d.cfg.SRTP == "sdes" {
		profile = srtp.ProtectionProfile(srtpAlgFromString(d.sdesSuite()))
	}
	cfg := transportConfig{mux: d.cfg.RTCPMux, silent: strings.EqualFold(d.cfg.RTCP, "off"), track: d.trackRTP.Load(), profile: profile}
	if cfg == (transportConfig{}) {
		ms, err := media.NewMediaSession(d.mediaIP, 0)
		return ms, nil, err
	}
	if d.mediaIP == nil {
		return nil, nil, errors.New("media session: local addr must be set") // as NewMediaSession
	}
	m, err := newRTPTransport(d.mediaIP, cfg)
	if err != nil {
		return nil, nil, err
	}
	return listenerSession(m.pair.RTP(), m.pair.RTCP()), m, nil
}

// listenerSession is NewMediaSession's session over caller-owned conns.
// InitWithListeners takes Laddr from the RTCP conn; RemoteSDP sets Raddr.
func listenerSession(rtp, rtcp net.PacketConn) *media.MediaSession {
	sess := &media.MediaSession{
		Codecs: []media.Codec{media.CodecAudioUlaw, media.CodecAudioAlaw, media.CodecTelephoneEvent8000},
		Mode:   "sendrecv",
	}
	sess.InitWithListeners(rtp, rtcp, &net.UDPAddr{})
	return sess
}

// withRTCPMux adds a=rtcp-mux for rtcp_mux=true to an offer, or to an answer
// whose offer's audio section carries it (RFC 5761 §5.1.1).
func (d *Diago) withRTCPMux(body []byte, role SDPRole, offer []byte) []byte {
	if !d.cfg.RTCPMux {
		return body
	}
	if audio, _, _ := sdp.AudioOnly(offer); role == SDPRoleAnswer && !mediapkg.HasSDPRTCPMux(audio) {
		return body
	}
	return applySDP(body, &types.SDPConfig{RTCPMux: new(true)})
}

// localEdits is what sipmaid adds to diago's render of a description: the
// advertised origin, rtcp-mux and CN. offer is the offer an answer replies to.
func (d *Diago) localEdits(body []byte, role SDPRole, offer []byte) []byte {
	return d.withCN(d.withRTCPMux(d.advertiseSDPOrigin(body), role, offer), role, offer)
}

// buildLocalSDP renders the call's description for the wire: diago's local
// SDP with the advertised origin, the step's `@sdp` edits, the WebRTC
// attributes and video section of a WebRTC leg, and in an answer the
// offer's other sections declined.
func (d *Diago) buildLocalSDP(c *call, step types.Step, role SDPRole, ds *dialog.State) ([]byte, error) {
	body, _, err := d.buildLocalSDPFor(c, step, role, ds, nil, 0, dialog.RoleUAS)
	return body, err
}

// buildLocalSDPFor is buildLocalSDP whose answer comes from the exchange
// (xds, xcseq, xdir) when open; fromFork reports that. Edits other than a
// codec narrowing drop the exchange and answer from the running session.
func (d *Diago) buildLocalSDPFor(c *call, step types.Step, role SDPRole, ds, xds *dialog.State, xcseq uint32, xdir dialog.Role) (body []byte, fromFork bool, err error) {
	var mid string
	var offer []byte
	var extra []sdp.Section
	var kept bool
	var rendered uint64
	local := func(b []byte) []byte { return d.localEdits(b, role, offer) }
	generate := func(useFork bool) bool {
		return c.media.do(func() {
			fromFork = false
			if role == SDPRoleAnswer {
				var ok bool
				if offer, ok = c.media.inbound[ds]; !ok {
					offer = c.media.inbound[nil]
				}
				_, mid, extra = sdp.AudioOnly(offer)
			}
			if useFork && role == SDPRoleAnswer && xds != nil {
				body, fromFork = answerExchange(c, xds, xcseq, xdir)
				kept = fromFork && c.media.pending.kept
			}
			if !fromFork {
				v := c.media.load()
				if d.keepingKey(c, v) {
					// LocalSDP would re-key the running session.
					dir := c.media.wishDir()
					if role == SDPRoleAnswer {
						audio, _, _ := sdp.AudioOnly(offer)
						dir = c.media.replyDir(sdpDirection(audio))
					}
					body = c.media.keptRender(dir)
				} else {
					body = v.sess.LocalSDP()
					c.media.renders++
					rendered = c.media.renders
				}
			}
		})
	}
	if !generate(true) {
		return nil, false, fmt.Errorf("diago %q: %w", d.name, errMediaStopped)
	}
	body = local(body)
	if step.SDP != nil {
		edited := applySDP(body, step.SDP)
		// A kept exchange settles direction, unless it would widen the
		// running session's, which only a fork resets; other edits change
		// media.
		changed := !sameAudio(body, edited)
		if kept {
			var base string
			c.media.do(func() { base = c.media.sessionDir() })
			changed = !sameMedia(edited, body, body, d.cfg.RTCPMux) || !within(sdpDirection(edited), base)
		}
		if fromFork && changed {
			// A codec narrowing re-negotiates the fork; any other edit
			// leaves the answer signaling only, from the running session.
			if d.narrowExchange(c, xds, xcseq, xdir, edited) && generate(true) && fromFork {
				body = local(body)
				edited = applySDP(body, step.SDP)
			}
			if !fromFork || !sameAudio(body, edited) {
				d.dropExchange(c, xds, xcseq, xdir)
				if !generate(false) {
					return nil, false, fmt.Errorf("diago %q: %w", d.name, errMediaStopped)
				}
				edited = applySDP(local(body), step.SDP)
			}
		}
		body = edited
	}
	body, err = d.decorateWebRTC(c, body, role == SDPRoleOffer, mid)
	if err != nil {
		return nil, false, err
	}
	c.media.do(func() {
		// The description as sent, edits included, is what the call holds:
		// a kept key renders from it, and a commit settles its direction.
		if rendered != 0 && rendered == c.media.renders {
			c.media.active = body
		}
		if x := c.media.pending; fromFork && x.answering(xds, xcseq, xdir) {
			if x.kept {
				x.answerDir, x.answerCN = sdpDirection(body), sdpCNPT(body)
			} else {
				x.forkRender = body
			}
		}
		if d.sdes() {
			body = c.media.stampOrigin(body)
		}
	})
	return sdp.Merge(body, sdp.Declined(extra)), fromFork, nil
}

// noteInboundSDP records a received description for the next answer on its
// dialog, so a re-INVITE or UPDATE answer declines what that offer carried.
func (d *Diago) noteInboundSDP(c *call, ds *dialog.State, body []byte) {
	if len(body) == 0 {
		return
	}
	c.media.do(func() {
		if c.media.inbound == nil {
			c.media.inbound = make(map[*dialog.State][]byte)
		}
		c.media.inbound[ds] = body
		c.media.inbound[nil] = body
	})
}

// applyRemoteSDP hands the audio section of the peer's SDP to the call's
// media session (see package sdp). On success the peer's telephone-event
// type goes in before anything can start RTP and, when startLeg is set and
// the call has a WebRTC leg, connectivity checks begin (controlling when
// this endpoint offered). On failure a WebRTC leg is failed; the media
// session is left as diago set it, which the callers explain.
func (d *Diago) applyRemoteSDP(c *call, body []byte, startLeg, controlling bool) error {
	audio, _, _ := sdp.AudioOnly(body)
	var err error
	if !c.media.do(func() {
		sess := c.media.load().sess
		if err = remoteSDP(sess, audio); err == nil {
			addPeerTelephoneEvent(sess, audio)
			c.wire.follow(audio)
			c.media.committed = audio
			c.media.setSessionDir(answerDirection(sdpDirection(audio)))
		}
	}) {
		err = errMediaStopped
	}
	if err != nil {
		if c.webrtc != nil {
			c.webrtc.fail(err)
		}
		return err
	}
	if startLeg {
		d.startWebRTC(c, body, controlling)
	}
	return nil
}

// isWebSocketTransport reports whether the transport is ws or wss.
func isWebSocketTransport(transport string) bool {
	return transport == types.TransportWS || transport == types.TransportWSS
}

// wsDialerMu serialises every sipgo.NewUA call, because the WebSocket
// transports take a copy of the package value ws.DefaultDialer inside it.
var wsDialerMu sync.Mutex

// newUserAgent builds the sipgo UA. On wss with an Origin, the HTTP Origin
// header rides on ws.DefaultDialer for the duration of the call: sipgo's
// TransportWS.init copies that value by struct (transport_ws.go:55), the wss
// dial upgrades with the copy, and no public hook reaches the copy. The value
// is restored before the mutex is released, so endpoints with other origins
// cannot cross.
func newUserAgent(transport, origin string, opts ...sipgo.UserAgentOption) (*sipgo.UserAgent, error) {
	wsDialerMu.Lock()
	defer wsDialerMu.Unlock()
	if transport == types.TransportWSS && origin != "" {
		prev := ws.DefaultDialer.Header
		ws.DefaultDialer.Header = ws.HandshakeHeaderHTTP(http.Header{"Origin": {origin}})
		defer func() { ws.DefaultDialer.Header = prev }()
	}
	return sipgo.NewUA(opts...)
}

// contactURIParams returns the URI parameters for this endpoint's Contact.
// RFC 7118 §5.2 puts transport=ws in the Contact for both ws and wss.
func (d *Diago) contactURIParams() sip.HeaderParams {
	if !d.isWebSocket() {
		return nil
	}
	params := sip.NewParams()
	params.Add("transport", "ws")
	return params
}

// pinTransport fixes the wire transport of an outbound request on a
// WebSocket endpoint. sipgo derives it from the R-URI or Route transport
// parameter when one is present (sip/request.go:131-147), and RFC 7118 puts
// transport=ws in Contact and Record-Route for wss as well, so an in-dialog
// request would otherwise leave over plain ws.
func (d *Diago) pinTransport(req *sip.Request) {
	t := strings.ToLower(d.cfg.Transport)
	if !isWebSocketTransport(t) {
		return
	}
	req.SetTransport(strings.ToUpper(t))
	if t == types.TransportWSS {
		req.Laddr = d.wssRequestLaddr()
	}
}

// wssRequestLaddr returns the local address the next wss request should
// claim, so that it rides the WebSocket the endpoint already holds.
//
// sipgo (through v1.6.0) keys the WSS pool by the local address:
// transport_wss.go passes laddr where addSingleflight expects raddr, so a
// request with an ephemeral local port never finds the connection the
// previous one opened and every request dials a new WebSocket. Behind a load
// balancer those dials land on different replicas, and digest nonces, the
// registration binding and in-dialog routing all break. The pool does hold
// the connection under its own local address as well, and sipgo looks a
// request up by its local address when that carries a port, so naming the
// live connection's address reuses it. When no connection is live (none yet,
// or the peer closed it and sipgo dropped it) the address goes back to
// host:0 and the next request dials afresh from an ephemeral port.
func (d *Diago) wssRequestLaddr() sip.Addr {
	d.mu.Lock()
	defer d.mu.Unlock()
	tl := d.client.TransportLayer()
	// lookup returns the pooled connection under key and gives back the
	// reference the lookup took: the pool's own reference keeps the socket.
	lookup := func(key string) sip.Connection {
		if key == "" {
			return nil
		}
		conn, err := tl.GetConnection(types.TransportWSS, key)
		if err != nil || conn == nil {
			return nil
		}
		_, _ = conn.TryClose()
		return conn
	}
	candidates := []string{d.wssConnKey}
	// The host:0 alias outlives a close (sipgo removes a connection's own
	// keys only), so a connection found through it counts only while its
	// own local-address key is still in the pool.
	if conn := lookup(d.wssLaddr.String()); conn != nil {
		candidates = append(candidates, conn.LocalAddr().String())
	}
	for _, key := range candidates {
		conn := lookup(key)
		if conn == nil {
			continue
		}
		if a, ok := conn.LocalAddr().(*net.TCPAddr); ok {
			d.wssConnKey = a.String()
			return sip.Addr{IP: a.IP, Port: a.Port, Hostname: a.IP.String()}
		}
	}
	d.wssConnKey = ""
	return d.wssLaddr
}

func generateSelfSignedCert(host string) (tls.Certificate, error) {
	if v, ok := certCache.Load(host); ok {
		return v.(tls.Certificate), nil
	}
	v, err, _ := certCacheGroup.Do(host, func() (any, error) {
		if v, ok := certCache.Load(host); ok {
			return v, nil
		}
		cert, err := newSelfSignedCert(host)
		if err != nil {
			return nil, err
		}
		certCache.Store(host, cert)
		return cert, nil
	})
	if err != nil {
		return tls.Certificate{}, err
	}
	return v.(tls.Certificate), nil
}

// newSelfSignedCert is the uncached cert factory. Use generateSelfSignedCert
// for normal endpoint setup; this exists for tests that need a fresh cert
// uncoupled from the process cache.
func newSelfSignedCert(host string) (tls.Certificate, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return tls.Certificate{}, err
	}

	// Random 128-bit serial — RFC 5280 §4.1.2.2 requires unique serial per
	// issuer, and these self-signed certs share their issuer (themselves).
	// Using a constant SerialNumber=1 confused TLS clients that cache by
	// (issuer, serial); randomizing fixes that. rand.Int returns [0, max),
	// so generate in [0, 2^128-1) and add 1 to guarantee a positive serial
	// (RFC 5280 §4.1.2.2 says serial MUST be positive).
	serialMax := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))
	serialMinusOne, err := rand.Int(rand.Reader, serialMax)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial := new(big.Int).Add(serialMinusOne, big.NewInt(1))

	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		NotBefore:             time.Now(),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}

	certDER, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}

	return tls.Certificate{
		Certificate: [][]byte{certDER},
		PrivateKey:  key,
	}, nil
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
