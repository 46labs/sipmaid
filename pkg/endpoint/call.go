package endpoint

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo/sip"
	"github.com/pion/rtcp"

	"github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/dialog"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
)

// ErrRTPNotInitialized reports that an endpoint has no armed RTP session
// yet. It is a readiness condition, not a configuration error: an endpoint
// arms its session in its own receive handler when the ACK lands, so a
// caller that reaches media before that handler runs can retry. Callers
// MUST distinguish it from real playback/recording failures (a missing
// file, a bad path) which retrying cannot fix.
var ErrRTPNotInitialized = errors.New("RTP session not initialized")

// ErrMediaDisabled reports that a call was created without a media session
// at all — OpenCall(name, false) for the benchmark's signaling-only bulk,
// or a server-created call for an INVITE that carried no SDP. Such a call
// can NEVER arm RTP, so callers must not treat it as a readiness condition
// and retry: it is a permanent property of the call.
var ErrMediaDisabled = errors.New("call has no media session")

// call holds the state scoped to a single call/dialog on an endpoint.
//
// This is the container the concurrent-dialog migration moves per-call state
// into, one field group at a time. During the migration an endpoint has exactly
// one current call (Diago.currentCall) and behavior is unchanged; a later phase
// holds many calls in a registry, resolved per inbound message by identity.
//
// Field access is serialized by the per-call mu below, so concurrent calls on
// one shared endpoint (the benchmark) do not contend on a single endpoint-wide
// lock. The 1:1 functional path locks its currentCall's mu, which is the same
// discipline with one call.
type call struct {
	// mu guards this call's mutable state (the maps, buffers, SDP, msgLog, and
	// media handles below). Held only for short field reads/writes — never
	// across a blocking wait or a nested lock acquisition (callsMu / d.mu).
	mu sync.Mutex

	// sendMu serializes RTP writes for THIS call across PlayAudio and the
	// comfort-noise generator (the underlying diago RTPSession.WriteRTP is not
	// safe for concurrent writers on the same session). It is per-call, not
	// endpoint-wide, so concurrent calls on a shared endpoint each write to
	// their own media session without serializing on one lock. PlayAudio holds
	// it across the whole play loop; CN acquires it per emit.
	sendMu sync.Mutex
	// sentAt is when the call's last send was due to end. Guarded by sendMu.
	sentAt time.Time
	// hold keeps the stream going between two plays (hold.go); nil when
	// none. sendsWaiting counts sends waiting for sendMu, and holdGen the
	// times the call or its early dialog ended (endCallHolds). holdsEnded
	// keeps holds from starting until the next initial INVITE, holdsClosed
	// after teardown. Guarded by holdMu, as the hold holds sendMu while it
	// sends.
	holdMu       sync.Mutex
	hold         *heldStream
	sendsWaiting int
	holdGen      uint64
	holdsEnded   bool
	holdsClosed  bool
	// g722 codes every WAV frame the call sends as G.722 on g722Writer's
	// stream, across plays and steps, as the far end's one decoder for the
	// stream expects. A new writer is a new stream (SSRC) and gets a new
	// encoder. Guarded by sendMu.
	g722       *audio.G722Encoder
	g722Writer *media.RTPPacketWriter

	// media owns the media and RTP sessions, packet path and received
	// descriptions (see mediaOwner). Once RTP arms, MonitorBackground reads
	// Raddr, so the running session takes no RemoteSDP after that.
	media *mediaOwner

	// dialogs is the per-call dialog state (Call-ID, CSeq, tags, route set,
	// fork branches). Each call owns its own Manager so concurrent calls do not
	// collide on dialog names ("default") or parent-name-keyed fork state.
	dialogs *dialog.Manager

	// From/To user parts of the INVITE that server-created this call. Written
	// before the call is published, never mutated, so they read without mu.
	initialFromUser string
	initialToUser   string

	// Last received message headers and body, for assertion evaluation.
	lastHeaders map[string]string
	lastBody    []byte

	// Last sent message headers and body for assertion evaluation.
	lastSentHeaders map[string]string
	lastSentBody    []byte

	// Negotiated SDP from the most recent INVITE or 200 OK exchange.
	// Not overwritten by ACK or other messages without SDP.
	// This is the REMOTE-side body (received). Kept for back-compat.
	negotiatedSDP []byte

	// localNegotiatedSDP is the sticky LOCAL-side counterpart: the SDP
	// body carried on the most recent SDP-bearing message THIS endpoint
	// SENT (offer in a sent INVITE, answer in a sent 2xx). Not
	// overwritten by SDP-less sends (ACK, PRACK without body, etc.):
	// SDP checks such as rtcp_mux_negotiated read it.
	localNegotiatedSDP []byte
	// sentOffers keeps, per INVITE awaiting its final, the local SDP and
	// owner before it offered; localOwner is the INVITE that set
	// localNegotiatedSDP. Guarded by call.mu.
	sentOffers map[inboundReq]sentOffer
	localOwner inboundReq

	// Last incoming Identity header verification result.
	lastReceivedSTIR *types.STIRResult

	// Message log — every inbound and outbound message for post-test audit;
	// lastLogged is when it last grew (LastMessage). Appended by logMessage.
	msgLog     []LoggedMessage
	lastLogged time.Time
	// finals holds each sent request a final response arrived for;
	// finalSeen is closed and replaced on each (AwaitFinal).
	finals    map[RequestCopy]bool
	finalSeen chan struct{}

	// Server transactions we still owe a response to, by method, latest
	// last (an overlapping re-INVITE is answered first). Guarded by call.mu.
	pendingTx map[string][]pendingTransaction

	// Pending INVITEs indexed by originating dialog (pointer identity), used to
	// build RFC 3261 §9.1-compliant CANCELs mirroring the INVITE's Via branch,
	// From-tag, Call-ID, and CSeq.
	pendingInvites map[*dialog.State][]*sip.Request

	// inviteAckRouting maps (Call-ID, INVITE CSeq, To-tag) to the dialog that
	// should receive the matching ACK.
	inviteAckRouting map[inviteAckKey]*dialog.State
	// autoAcks marks the ACK routes of auto-answered refreshes; autoAnswered
	// lists those refreshes. Under mu.
	autoAcks     map[inviteAckKey]bool
	autoAnswered []AutoAnswer
	// autoInFlight counts refresh answers not yet recorded; autoDone, on mu,
	// is signalled as each is.
	autoInFlight int
	autoDone     *sync.Cond

	// offerMu orders the outbound offer count against classifying an
	// inbound refresh; offersOut counts in-dialog INVITE, UPDATE and PRACK
	// transactions this side sent that have no final response yet.
	offerMu   sync.Mutex
	offersOut int

	// webrtc is set for media=webrtc: the ICE transport under the media
	// session and the handshake state. nil on a plain RTP call.
	webrtc *webrtcLeg
	// rtcpMux is set for a plain RTP call with rtcp_mux=true.
	wire *rtpTransport
	// frames labels the audio frames the call receives (frames_in_order);
	// nil when not tracked or before RTP armed.
	frames atomic.Pointer[mediapkg.Frames]

	// observer is the runner's, installed at observerSince: RTP that arrived
	// earlier is not its step's (arrivedSince). Guarded by mu.
	observer      RTPObserver
	observerSince time.Time

	// externalRTCPRead / externalRTCPWrite are the runner-provided RTCP
	// handlers from SetRTCPHandlers. Diago internally owns the
	// rtpSess.OnReadRTCP / OnWriteRTCP registration so the capture
	// hook fires alongside the external handler.
	externalRTCPRead  func(rtcp.Packet)
	externalRTCPWrite func(rtcp.Packet)

	// Recording state — set by RecordAudio, cleared by StopRecording.
	recordCancel func()
	recordFile   string

	// incoming carries observed inbound messages (requests and responses not
	// routed to a tx observer) to the matcher; pendingMsgs is the out-of-order
	// stash Expect buffers non-matching messages into (cap pendingMsgsLimit,
	// drop-oldest). Both guarded by call.mu on the stash path.
	incoming    chan incomingMsg
	pendingMsgs []incomingMsg

	// pendingTxNotify wakes waitForPendingTx when a server transaction is
	// inserted into pendingTx, and cancelAnsweredByTxLayer when a CANCEL is
	// observed, replacing a per-call 10ms poll ticker. Buffered
	// (cap 1) with non-blocking send: a retained signal guarantees no missed
	// wakeup between the pendingTx check and the wait, and a dropped send is
	// harmless because the waiter re-checks pendingTx on wake.
	pendingTxNotify chan struct{}

	// cancels holds each CANCEL OnCancel observed, in order; each
	// satisfies one scripted 200 on its dialog (see takeCancel).
	cancels []observedCancel

	// unackedFinals lists sent INVITEs, by Call-ID and CSeq, whose final arrived and
	// that no ACK step has taken yet, in arrival order; ackedFinals keeps
	// a retransmitted final from re-listing one. Guarded by call.mu.
	unackedFinals []inboundReq
	ackedFinals   map[inboundReq]bool

	// reinviteMu serializes inbound re-INVITE classification through
	// transaction publication; reinviteSnaps holds the O/A state each
	// open inbound update started from. See Diago.classifyReInvite.
	reinviteMu    sync.Mutex
	reinviteSnaps map[*dialog.State]reinviteSnapshot

	// arrivals counts requests by RequestCopy as the transport read them,
	// retransmissions included. Guarded by call.mu.
	arrivals map[RequestCopy]int
	// acksHandled holds the ACKs this call's handlers have finished with;
	// ackSignal, when set, is closed on the next one. Guarded by call.mu.
	acksHandled map[RequestCopy]bool
	ackSignal   chan struct{}
	// responseArrivals counts responses the same way. Guarded by call.mu.
	responseArrivals map[ResponseCopy]int
	// sent holds the originals a @retransmit copy repeats; received is the
	// wireHash each receiving step took, by Index. repeats are inbound
	// retransmissions, inSeen what came before them; repeatSignal is closed
	// on the next repeat. Guarded by call.mu.
	sent         []*sentMsg
	lastCopyAt   time.Time
	received     map[int]uint64
	repeats      []*repeatMsg
	inSeen       map[uint64]bool
	repeatSignal chan struct{}
	acksSeen     map[uint64]bool
	// lastSentReq / lastReceivedReq identify the last request sent and
	// received, by top Via. Guarded by call.mu.
	lastSentReq, lastReceivedReq RequestCopy
	// lastSentResp / lastReceivedResp identify the last response sent and
	// received. Guarded by call.mu.
	lastSentResp, lastReceivedResp ResponseCopy
	// lastSentURI / lastReceivedURI are those requests' Request-URIs.
	// Guarded by call.mu.
	lastSentURI, lastReceivedURI string
	// lastSentReason / lastReceivedReason are the reason phrases of the last
	// response sent and received. Guarded by call.mu.
	lastSentReason, lastReceivedReason string
	// lastReceivedSource / lastSentDest are the peer addresses of the last
	// received and sent messages. Guarded by call.mu.
	lastReceivedSource, lastSentDest string

	// inboundOrder lists received requests per method in send order (see
	// noteInbound), for Step.ExpectedRequestOrdinal. Guarded by call.mu.
	inboundOrder map[string][]inboundReq
}

// newCall returns a call with its inbound channel initialized. The buffer size
// matches the historical endpoint-level incoming channel.
// logMessage appends e to the message log and stamps the time. The caller
// holds mu.
func (c *call) logMessage(e LoggedMessage) {
	c.msgLog = append(c.msgLog, e)
	if !e.Probe {
		c.lastLogged = time.Now()
	}
}

// noteFinal records that a final response arrived for the request rc
// identifies (responseCopyOf) and wakes awaitFinal. The caller holds mu.
func (c *call) noteFinal(rc RequestCopy) {
	if c.finals == nil {
		c.finals = make(map[RequestCopy]bool)
	}
	c.finals[rc] = true
	if c.finalSeen != nil {
		close(c.finalSeen)
	}
	c.finalSeen = make(chan struct{})
}

// awaitFinal blocks until a final response arrived for the request rc
// identifies, or ctx ends.
func (c *call) awaitFinal(ctx context.Context, rc RequestCopy) error {
	for {
		c.mu.Lock()
		done := c.finals[rc]
		if c.finalSeen == nil {
			c.finalSeen = make(chan struct{})
		}
		seen := c.finalSeen
		c.mu.Unlock()
		if done {
			return nil
		}
		select {
		case <-seen:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Inbound queue depths: the functional call's steps may let messages pile
// up; a benchmark call carries a handful, and 40k of them hold 100 slots
// each for nothing.
const (
	callQueue    = 100
	sessionQueue = 16
)

func newCall() *call { return newCallQueue(callQueue) }

func newCallQueue(depth int) *call {
	c := &call{
		incoming:        make(chan incomingMsg, depth),
		pendingTxNotify: make(chan struct{}, 1),
		media:           &mediaOwner{},
	}
	c.autoDone = sync.NewCond(&c.mu)
	return c
}

// mediaSession is the call's media session, nil on a media-less call.
func (c *call) mediaSession() *media.MediaSession { return c.media.load().sess }

// setMediaSession publishes ms as the call's media session, before RTP.
func (c *call) setMediaSession(ms *media.MediaSession) {
	c.media.do(func() {
		v := *c.media.load()
		v.sess = ms
		c.media.publish(v)
	})
}

// topPendingTx returns the latest pending transaction for method. Caller
// holds c.mu.
func (c *call) topPendingTx(method string) (pendingTransaction, bool) {
	stack := c.pendingTx[method]
	if len(stack) == 0 {
		return pendingTransaction{}, false
	}
	return stack[len(stack)-1], true
}

// pendingIn finds method's newest pending transaction on dialogName. Caller
// holds c.mu.
func (c *call) pendingIn(method, dialogName string, out *pendingTransaction) bool {
	for _, pt := range slices.Backward(c.pendingTx[method]) {
		if pt.dialog != nil && forkParentName(pt.dialog) == dialogName {
			*out = pt
			return true
		}
	}
	return false
}

// removePendingTx removes method's pending transaction tx. Caller holds
// c.mu.
func (c *call) removePendingTx(method string, tx sip.ServerTransaction) {
	removeFirst(c.pendingTx, method, func(pt pendingTransaction) bool { return pt.tx == tx })
}

// removeFirst deletes the first element of m[k] that match reports, and the
// key once its list is empty.
func removeFirst[K comparable, V any](m map[K][]V, k K, match func(V) bool) {
	list := m[k]
	if i := slices.IndexFunc(list, match); i >= 0 {
		list = slices.Delete(slices.Clone(list), i, i+1)
	}
	if len(list) == 0 {
		delete(m, k)
		return
	}
	m[k] = list
}

// inboundReq identifies a request by Call-ID and CSeq; dialog is the
// endpoint dialog name a received one was attributed to.
type inboundReq struct {
	callID string
	cseq   uint32
	dialog string
}

// noteInbound records a received request in send order: by CSeq within a
// dialog (RFC 3261 §12.2.1.1), since sipgo's per-request goroutines can
// swap two sent back to back. Caller holds c.mu.
func (c *call) noteInbound(method string, r inboundReq) {
	if c.inboundOrder == nil {
		c.inboundOrder = make(map[string][]inboundReq)
	}
	list := c.inboundOrder[method]
	i := slices.IndexFunc(list, func(prev inboundReq) bool { return prev.callID == r.callID && prev.cseq > r.cseq })
	if i < 0 {
		i = len(list)
	}
	c.inboundOrder[method] = slices.Insert(list, i, r)
}

// inboundIn returns the method requests received on dialogName, in send
// order. Caller holds c.mu.
func (c *call) inboundIn(method, dialogName string) []inboundReq {
	var out []inboundReq
	for _, r := range c.inboundOrder[method] {
		if r.dialog == dialogName {
			out = append(out, r)
		}
	}
	return out
}

// pendingByOrdinal finds the pending transaction for the ordinal-th method
// request received on dialogName (1-based, see noteInbound). Caller holds c.mu.
func (c *call) pendingByOrdinal(method, dialogName string, ordinal int, out *pendingTransaction) bool {
	list := c.inboundIn(method, dialogName)
	if ordinal < 1 || ordinal > len(list) {
		return false
	}
	want := list[ordinal-1]
	for _, pt := range c.pendingTx[method] {
		if pt.req != nil && msgCallID(pt.req) == want.callID && cseqNo(pt.req) == want.cseq {
			*out = pt
			return true
		}
	}
	return false
}

// observedCancel is a CANCEL OnCancel saw, by the endpoint dialog name its
// INVITE was attributed to.
type observedCancel struct {
	req    *sip.Request
	dialog string
	used   bool
}

// takeCancel marks the oldest unmatched CANCEL on dialogName as answered by
// a scripted 200. Caller holds c.mu.
func (c *call) takeCancel(dialogName string) bool {
	for i := range c.cancels {
		if !c.cancels[i].used && c.cancels[i].dialog == dialogName {
			c.cancels[i].used = true
			return true
		}
	}
	return false
}

// addPendingInvite records a sent INVITE as cancellable. Overlapping
// re-INVITEs each stay listed until their own final. Caller holds c.mu.
func (c *call) addPendingInvite(ds *dialog.State, req *sip.Request) {
	c.pendingInvites[ds] = append(c.pendingInvites[ds], req)
}

// dropPendingInvite removes ds's INVITE with this CSeq. Caller holds c.mu.
func (c *call) dropPendingInvite(ds *dialog.State, cseq uint32) {
	removeFirst(c.pendingInvites, ds, func(req *sip.Request) bool { return cseqNo(req) == cseq })
}

// latestPendingInvite returns ds's most recent INVITE still awaiting a
// final, the one a CANCEL step targets. Caller holds c.mu.
func (c *call) latestPendingInvite(ds *dialog.State) *sip.Request {
	list := c.pendingInvites[ds]
	if len(list) == 0 {
		return nil
	}
	return list[len(list)-1]
}

// noteInviteFinal records the final to a sent INVITE. Caller holds c.mu.
func (c *call) noteInviteFinal(callID string, cseq uint32) {
	key := inboundReq{callID: callID, cseq: cseq}
	if !c.ackedFinals[key] && !slices.Contains(c.unackedFinals, key) {
		c.unackedFinals = append(c.unackedFinals, key)
	}
}

// takeAckTarget returns the CSeq an ACK on callID acknowledges: the INVITE
// whose final arrived last and is not yet ACKed, else fallback. Caller
// holds c.mu.
func (c *call) takeAckTarget(callID string, fallback uint32) uint32 {
	for i, key := range slices.Backward(c.unackedFinals) {
		if key.callID != callID {
			continue
		}
		c.unackedFinals = slices.Delete(c.unackedFinals, i, i+1)
		if c.ackedFinals == nil {
			c.ackedFinals = make(map[inboundReq]bool)
		}
		c.ackedFinals[key] = true
		return key.cseq
	}
	return fallback
}

func (c *call) requestCopies(key RequestCopy) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.arrivals[key]
}

// ackHandled records an ACK as handled: its answer applied and RTP armed.
func (c *call) ackHandled(key RequestCopy) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.acksHandled == nil {
		c.acksHandled = map[RequestCopy]bool{}
	}
	c.acksHandled[key] = true
	if c.ackSignal != nil {
		close(c.ackSignal)
		c.ackSignal = nil
	}
}

// awaitAck waits until the ACK key is handled, or ctx ends.
func (c *call) awaitAck(ctx context.Context, key RequestCopy) error {
	for {
		c.mu.Lock()
		if c.acksHandled[key] {
			c.mu.Unlock()
			return nil
		}
		if c.ackSignal == nil {
			c.ackSignal = make(chan struct{})
		}
		signal := c.ackSignal
		c.mu.Unlock()
		select {
		case <-signal:
		case <-ctx.Done():
			return fmt.Errorf("ACK CSeq %d branch %s not handled: %w", key.CSeq, key.Branch, ctx.Err())
		}
	}
}

func (c *call) responseCopies(key ResponseCopy) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.responseArrivals[key]
}

// sendStart is when a send asked for at (zero for now) begins: no earlier
// than the previous send was due to end, nor than now. The caller holds sendMu.
func (c *call) sendStart(at time.Time) time.Time {
	now := time.Now()
	if at.IsZero() {
		at = now
	}
	if at.Before(c.sentAt) {
		at = c.sentAt
		if at.Before(now) {
			at = now
		}
	}
	return at
}

// resumeClock runs the writer's RTP clock through the pause from the last
// send's end to the first packet of a send starting at at (RFC 3550 §5.1).
// The caller holds sendMu and sets sentAt when the send ends.
func (c *call) resumeClock(w *media.RTPPacketWriter, rate int, at time.Time) {
	if !c.sentAt.IsZero() {
		w.DelayTimestamp(uint32((max(at.Sub(c.sentAt), 0) + sendWait).Seconds() * float64(rate)))
	}
}

// sendWait is the 20 ms frame every send waits before its first packet.
const sendWait = 20 * time.Millisecond

func (c *call) takeContinuity() (mediapkg.ContinuityWindow, bool) {
	if c == nil {
		return mediapkg.ContinuityWindow{}, false
	}
	return c.wire.takeContinuity()
}

// takeFrames returns the frames_in_order window since the last take, up to
// end; false when the call's frames are not tracked. A tracked call whose
// RTP never armed has an empty window.
func (c *call) takeFrames(tracked bool, end time.Time) (mediapkg.FramesWindow, bool) {
	if c == nil || !tracked {
		return mediapkg.FramesWindow{}, false
	}
	if f := c.frames.Load(); f != nil {
		return f.Take(end), true
	}
	return mediapkg.FramesWindow{}, true
}

func (c *call) markGap() {
	if c != nil {
		c.wire.markGap()
	}
}

func (c *call) takeGap(end time.Time) (mediapkg.GapWindow, bool) {
	if c == nil {
		return mediapkg.GapWindow{}, false
	}
	return c.wire.takeGap(end)
}

func (c *call) ssrcSources() ([]mediapkg.SSRCCount, bool) {
	if c == nil {
		return nil, false
	}
	return c.wire.sources()
}

func (c *call) srtpCounts() mediapkg.SRTPCounts {
	if c == nil {
		return mediapkg.SRTPCounts{}
	}
	return c.wire.srtpCounts()
}

// lastRTPArrival is when the RTP datagram diago last read arrived; zero on
// a media-less call. Only the receive pump reads RTP.
func (c *call) lastRTPArrival() time.Time {
	switch {
	case c.webrtc != nil:
		return c.webrtc.transport.LastRTPArrival()
	case c.wire != nil:
		return c.wire.pair.LastRTPArrival()
	}
	return time.Time{}
}

// rtcpOnRTPPort counts RTCP that arrived on the RTP port.
func (c *call) rtcpOnRTPPort() int64 {
	switch {
	case c == nil:
		return 0
	case c.webrtc != nil && c.webrtc.plain:
		return c.webrtc.transport.RTCPCount()
	case c.wire == nil:
		return 0
	}
	return c.wire.onRTPPort.Load()
}

// committedCodecs is the committed session's common codecs plus its
// telephone-event entry, which addPeerTelephoneEvent adds outside the common
// set, and CN when both committed descriptions carry it (cn=true).
func (c *call) committedCodecs() []mediapkg.CodecPT {
	var out []mediapkg.CodecPT
	add := func(codec media.Codec) {
		cc := mediapkg.CodecPT{Name: codec.Name, PayloadType: codec.PayloadType}
		if !slices.Contains(out, cc) {
			out = append(out, cc)
		}
	}
	c.media.do(func() {
		sess := c.media.load().sess
		if sess == nil {
			return
		}
		for _, codec := range sess.CommonCodecs() {
			add(codec)
		}
		for _, codec := range sess.Codecs {
			if strings.EqualFold(codec.Name, "telephone-event") {
				add(codec)
			}
		}
		if pt := negotiatedCN(c.media.active, c.media.committed); pt >= 0 {
			add(media.Codec{Name: "CN", PayloadType: uint8(pt)})
		}
	})
	return out
}

func (c *call) lastRequestURI(sent bool) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sent {
		return c.lastSentURI
	}
	return c.lastReceivedURI
}

func (c *call) lastReason(sent bool) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sent {
		return c.lastSentReason
	}
	return c.lastReceivedReason
}

func (c *call) lastRequestCopy(sent bool) RequestCopy {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sent {
		return c.lastSentReq
	}
	return c.lastReceivedReq
}

func (c *call) lastResponseCopy(sent bool) ResponseCopy {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sent {
		return c.lastSentResp
	}
	return c.lastReceivedResp
}

// copySettle is how long the far end gets to react to the last copy before
// it is counted or audited: T1, the scale a retransmission race plays out on.
const copySettle = 500 * time.Millisecond

// awaitRetransmits gives the far end copySettle after the call's last copy.
func (c *call) awaitRetransmits() {
	c.mu.Lock()
	last := c.lastCopyAt
	c.mu.Unlock()
	if wait := time.Until(last.Add(copySettle)); !last.IsZero() && wait > 0 {
		time.Sleep(wait)
	}
}

// closeMedia closes the call's RTP and media sessions on the owner, which
// then ends; a later media request is refused.
func (c *call) closeMedia() {
	c.closeHolds()
	c.media.stop(func() {
		c.media.pending = nil
		v := c.media.load()
		// RTP first: it stops the RTCP monitor goroutines.
		if v.rtp != nil {
			_ = v.rtp.Close()
		}
		// Then the media session, which closes the RTP/RTCP sockets.
		if v.sess != nil {
			_ = v.sess.Close()
		}
	})
}
