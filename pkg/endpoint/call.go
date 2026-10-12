package endpoint

import (
	"errors"
	"sync"

	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo/sip"
	"github.com/pion/rtcp"

	"github.com/46labs/sipmaid/pkg/dialog"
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

	// mediaMu serializes offer/answer access to mediaSess for THIS call.
	// diago's MediaSession guards none of its own fields, so LocalSDP and
	// RemoteSDP race when one runs in a sipgo receive goroutine and the
	// other in the step goroutine (LocalSDP writes the very fields
	// RemoteSDP reads). sipmaid owns this lock rather than depending on a
	// fork of the dep. Held only across the dep call itself.
	//
	// It does NOT cover MonitorBackground, which diago starts inside
	// initRTP and which reads Raddr for the session's lifetime — that one
	// stays out of reach, which is why RemoteSDP is still gated on
	// rtpSess == nil.
	mediaMu sync.Mutex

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
	// overwritten by SDP-less sends (ACK, PRACK without body, etc.).
	// Cluster-5 #7 followup — required so rtcp_mux_negotiated and
	// similar SDP-inspection checks can look at the actual O/A body
	// regardless of what non-SDP message was sent last.
	localNegotiatedSDP []byte

	// inboundSDP is the latest description received per dialog, with the
	// latest of any dialog under the nil key. An answer declines the
	// non-audio sections of its dialog's entry, which diago never sees.
	// Guarded by mediaMu.
	inboundSDP map[*dialog.State][]byte

	// Last incoming Identity header verification result.
	lastReceivedSTIR *types.STIRResult

	// Message log — every inbound and outbound message for post-test audit.
	msgLog []LoggedMessage

	// Server transactions for received requests we still owe a response to,
	// keyed by method. Guarded by call.mu.
	pendingTx map[string]pendingTransaction

	// Pending INVITEs indexed by originating dialog (pointer identity), used to
	// build RFC 3261 §9.1-compliant CANCELs mirroring the INVITE's Via branch,
	// From-tag, Call-ID, and CSeq.
	pendingInvites map[*dialog.State]*sip.Request

	// inviteAckRouting maps (Call-ID, INVITE CSeq, To-tag) to the dialog that
	// should receive the matching ACK.
	inviteAckRouting map[inviteAckKey]*dialog.State

	// Media fields — initialized in Start(), used after SDP exchange.
	mediaSess *media.MediaSession
	// webrtc is set for media=webrtc: the ICE transport under mediaSess and
	// the handshake state. nil on a plain RTP call.
	webrtc    *webrtcLeg
	rtpSess   *media.RTPSession
	rtpReader *media.RTPPacketReader
	rtpWriter *media.RTPPacketWriter
	rtpRW     RTPReaderWriter // active read/write path (raw session or observer wrapper)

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
	// inserted into pendingTx, replacing a per-call 10ms poll ticker. Buffered
	// (cap 1) with non-blocking send: a retained signal guarantees no missed
	// wakeup between the pendingTx check and the wait, and a dropped send is
	// harmless because the waiter re-checks pendingTx on wake.
	pendingTxNotify chan struct{}
}

// newCall returns a call with its inbound channel initialized. The buffer size
// matches the historical endpoint-level incoming channel.
func newCall() *call {
	return &call{
		incoming:        make(chan incomingMsg, 100),
		pendingTxNotify: make(chan struct{}, 1),
	}
}
