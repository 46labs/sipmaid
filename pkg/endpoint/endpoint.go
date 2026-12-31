// Package endpoint defines the Endpoint interface for SIP endpoint abstraction
// and provides a Mock implementation for testing.
package endpoint

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtcp"

	"github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/capture"
	"github.com/46labs/sipmaid/pkg/dialog"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
)

// TransportContext holds transport-layer metadata captured during a SIP connection.
type TransportContext struct {
	TLS *tls.ConnectionState
}

// Endpoint abstracts a SIP endpoint that can send and receive messages.
// Session is the real implementation, one per call on a Diago; Mock is the
// test double, reporting zero values where it keeps no state.
type Endpoint interface {
	Name() string
	Start(ctx context.Context, cfg types.Participant) error
	Send(ctx context.Context, step types.Step) error
	Expect(ctx context.Context, step types.Step, timeout time.Duration) (types.Step, error)
	// PlayAudio plays file p.Count times (once for 0), p.Gap apart.
	PlayAudio(ctx context.Context, file string, p audio.Playback) error
	RecordAudio(ctx context.Context, file string) error
	RtpReader() *media.RTPPacketReader
	// ReceiveRTP opens a receive window: RtpReader reads the RTP that
	// arrives after it. Outside a window received RTP is discarded.
	ReceiveRTP() (release func())
	RtpWriter() *media.RTPPacketWriter
	StopRecording() (string, error)
	Stop() error

	// MessageLog returns all messages seen by this endpoint. Used by the
	// post-test audit to verify every message was accounted for by a step.
	MessageLog() []LoggedMessage
	// MarkConsumed marks the i-th message in the log as consumed by a test step.
	MarkConsumed(index int)

	// SetDialog switches the active dialog by name (creates if new).
	SetDialog(name string)
	// DialogManager returns the dialog manager for variable resolution.
	DialogManager() *dialog.Manager

	// LastReceivedHeaders returns all headers from the last received SIP message.
	LastReceivedHeaders() map[string]string
	// LastReceivedBody returns the body from the last received SIP message.
	LastReceivedBody() []byte

	// LastSentHeaders returns all headers from the last sent SIP message.
	LastSentHeaders() map[string]string
	// LastSentBody returns the body from the last sent SIP message.
	LastSentBody() []byte

	// LocalNegotiatedSDP returns the SDP body carried on the most recent
	// SDP-bearing message THIS endpoint sent (offer in a sent INVITE,
	// answer in a sent 2xx). Sticky: not overwritten by subsequent
	// SDP-less messages (ACK, in-dialog PRACK without body, etc.).
	//
	// SDP checks such as rtcp_mux_negotiated read it, whatever was sent
	// last.
	LocalNegotiatedSDP() []byte

	// RemoteNegotiatedSDP returns the SDP body carried on the most recent
	// SDP-bearing message this endpoint RECEIVED. Sticky, same as
	// LocalNegotiatedSDP. Equivalent to NegotiatedSDP() but explicit
	// about direction.
	RemoteNegotiatedSDP() []byte

	// SetRTPObserver installs an observer that is notified for every RTP
	// packet read or written. Pass nil to remove the observer.
	SetRTPObserver(obs RTPObserver)

	// SetRTCPHandlers installs callbacks called for every inbound and
	// outbound RTCP packet. Replaces existing handlers; pass nil to
	// clear a slot. Internally, Diago retains ownership of the
	// rtpSess.OnReadRTCP / OnWriteRTCP registration so the capture
	// hook fires in parallel with the runner-supplied handler.
	SetRTCPHandlers(onRead, onWrite func(rtcp.Packet))

	// SetCapture installs a pcap writer that records SIP, RTP, and
	// RTCP traffic observed by this endpoint. Pass nil to disable.
	// Intended to be called BEFORE Start; changing the writer during
	// an active call is unsupported.
	SetCapture(w *capture.Writer)

	// RTPSession returns the underlying *media.RTPSession for RTCP hook
	// registration by the runner. Returns nil if RTP is not yet initialized.
	RTPSession() *media.RTPSession

	// LastReceivedTransport returns the transport-layer context captured for
	// the last received SIP connection (e.g. TLS state after handshake).
	LastReceivedTransport() TransportContext
	// LastSentTransport returns the transport-layer context captured for
	// the last sent SIP connection.
	LastSentTransport() TransportContext

	// LastReceivedSTIR returns the most recent STIR/SHAKEN Identity-header
	// verification result, or nil if verification was not configured or
	// no INVITE has been received yet.
	LastReceivedSTIR() *types.STIRResult

	// WebRTCState reports the ICE and DTLS-SRTP state of a media=webrtc
	// endpoint; zero for any other endpoint.
	WebRTCState() WebRTCState

	// AwaitMedia blocks until the endpoint's media is armed: on a
	// media=webrtc endpoint that is after ICE and the DTLS-SRTP handshake,
	// which complete after the ACK. Returns the leg's error if it failed,
	// ctx's error if it ends first, nil at once on plain RTP.
	AwaitMedia(ctx context.Context) error

	// SendDTMF sends digits as RFC 4733 telephone-events on the media
	// stream, one event per digit, and returns when the last end packet
	// went out.
	SendDTMF(ctx context.Context, digits string) error

	// NegotiatedCodec is the name of the audio codec the media session
	// settled on ("PCMU", "PCMA", "opus"), empty before negotiation or
	// without media.
	NegotiatedCodec() string

	// AwaitRetransmits gives the far end T1 to react to the last
	// @retransmit copy; the runner waits on it before judging the scenario.
	AwaitRetransmits()
	// CountCopies turns on counting request and response arrivals at the
	// transport (`@assert.copies`) and keeping the repeats a @retransmit
	// step reads; RequestCopies and ResponseCopies are the
	// counts for key, LastRequestCopy and LastResponseCopy the identity of
	// the last request or response sent or received.
	CountCopies()
	RequestCopies(key RequestCopy) int
	LastRequestCopy(sent bool) RequestCopy
	// AwaitAck waits until this endpoint has handled the ACK key (its
	// answer applied, RTP armed), or ctx ends: an ACK between two
	// controlled endpoints is handled on the receiver's own goroutine.
	AwaitAck(ctx context.Context, key RequestCopy) error
	ResponseCopies(key ResponseCopy) int
	LastResponseCopy(sent bool) ResponseCopy
	// LastRequestURI is the Request-URI of the last request sent or received
	// (`@assert.ruri`).
	LastRequestURI(sent bool) string
	// LastReason is the reason phrase of the last response sent or received
	// (`@assert.reason`).
	LastReason(sent bool) string
	// CommittedCodecs are the codecs the committed media session negotiated
	// (`rtp_codec`); nil without one.
	CommittedCodecs() []mediapkg.CodecPT
	// SRTPCounts counts inbound datagrams by whether they authenticated
	// under the committed remote SDES key.
	SRTPCounts() mediapkg.SRTPCounts
	// TakeContinuity returns the rtp_continuous window since the last take,
	// false when the call's RTP is not tracked.
	TakeContinuity() (mediapkg.ContinuityWindow, bool)
	// TakeFrames returns the frames_in_order window since the last take, up
	// to end, the step's media end; false when the call's frames are not
	// tracked.
	TakeFrames(end time.Time) (mediapkg.FramesWindow, bool)
	// MarkGap opens the rtp_max_gap window at a step's start; TakeGap closes
	// it at the step's media end, false when the call's RTP is not tracked.
	MarkGap()
	TakeGap(end time.Time) (mediapkg.GapWindow, bool)
	// SSRCSources is every SSRC the call received from its start, false when
	// the call's RTP is not tracked (ssrc_constant).
	SSRCSources() ([]mediapkg.SSRCCount, bool)
	// RTCPOnRTPPort counts the RTCP packets that arrived on the call's RTP
	// port (`rtcp_mux=true`, RFC 5761).
	RTCPOnRTPPort() int64
	// AutoAnswered lists the session refreshes and OPTIONS answered without
	// a step (@session.refresh answer, @options.answer).
	AutoAnswered() []AutoAnswer
	// @options.answer (options.go).
	AnswerOptions(status int)
	ClaimOptions(sentBy string) (release func())
	SentBy() string
	// LastMessage is when the call last logged a SIP message, sent or
	// received; zero before any. The audit waits out a quiet window from it.
	LastMessage() time.Time
	// UnansweredSince reports whether a request received at t or later
	// still waits for a step to answer it; the RTCP wait ends on one.
	UnansweredSince(t time.Time) bool
	// AwaitFinal blocks until a final response arrived for the request req
	// identifies (LastRequestCopy), or ctx ends; cleanup waits on its BYEs.
	AwaitFinal(ctx context.Context, req RequestCopy) error
}

// Compile-time interface satisfaction checks.
var (
	_ Endpoint = (*Mock)(nil)
	_ Endpoint = (*Diago)(nil)
	_ Endpoint = (*Session)(nil)
)

// Mock is a test double for Endpoint. It records sent messages and plays back
// queued responses via a channel.
type Mock struct {
	name             string
	sent             []types.Step
	responses        chan types.Step
	lastHeaders      map[string]string
	lastBody         []byte
	lastSentHeaders  map[string]string
	lastSentBody     []byte
	negotiatedSDP    []byte // sticky REMOTE-side SDP (see RemoteNegotiatedSDP)
	localNegSDP      []byte // sticky LOCAL-side SDP
	lastReceivedSTIR *types.STIRResult
	lastURI          map[bool]string // Request-URI by sent
	lastReason       map[bool]string // reason phrase by sent
	webrtc           WebRTCState
	mu               sync.Mutex
}

// NewMock creates a new Mock endpoint with the given name.
func NewMock(name string) *Mock {
	return &Mock{
		name:      name,
		responses: make(chan types.Step, 100),
	}
}

// Name returns the endpoint name.
func (m *Mock) Name() string {
	return m.name
}

// Start is a no-op for the mock endpoint.
func (m *Mock) Start(_ context.Context, _ types.Participant) error {
	return nil
}

// Send records the step in the sent list.
func (m *Mock) Send(_ context.Context, step types.Step) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, step)
	return nil
}

// Expect waits for a queued response matching the expected step within the timeout.
// It returns the first available response or an error if the timeout expires.
func (m *Mock) Expect(ctx context.Context, _ types.Step, timeout time.Duration) (types.Step, error) {
	select {
	case resp := <-m.responses:
		return resp, nil
	case <-time.After(timeout):
		return types.Step{}, fmt.Errorf("mock endpoint %q: timeout waiting for response after %v", m.name, timeout)
	case <-ctx.Done():
		return types.Step{}, ctx.Err()
	}
}

// PlayAudio is a no-op for the mock endpoint.
func (m *Mock) PlayAudio(context.Context, string, audio.Playback) error {
	return nil
}

// RecordAudio is a no-op for the mock endpoint.
func (m *Mock) RecordAudio(_ context.Context, _ string) error {
	return nil
}

// StopRecording is a no-op for the mock endpoint.
func (m *Mock) StopRecording() (string, error) {
	return "", nil
}

// Stop is a no-op for the mock endpoint.
func (m *Mock) Stop() error {
	return nil
}

func (m *Mock) RtpReader() *media.RTPPacketReader {
	return nil
}
func (m *Mock) ReceiveRTP() func() { return func() {} }
func (m *Mock) RtpWriter() *media.RTPPacketWriter {
	return nil
}

// MessageLog returns an empty log for the mock endpoint.
func (m *Mock) MessageLog() []LoggedMessage { return nil }

// MarkConsumed is a no-op for the mock endpoint.
func (m *Mock) MarkConsumed(_ int) {}

// SetDialog is a no-op for the mock endpoint.
func (m *Mock) SetDialog(_ string) {}

// DialogManager returns nil for the mock endpoint.
func (m *Mock) DialogManager() *dialog.Manager { return nil }

// LastReceivedHeaders returns a defensive copy of the last received headers.
// Callers may iterate or mutate without affecting subsequent reads.
func (m *Mock) LastReceivedHeaders() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.lastHeaders)
}

// LastReceivedBody returns a defensive copy of the last received body.
// bytes.Clone(nil) returns nil, preserving the "no body" signal.
func (m *Mock) LastReceivedBody() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return bytes.Clone(m.lastBody)
}

// SetLastReceived stores headers and body for assertion testing.
func (m *Mock) SetLastReceived(headers map[string]string, body []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastHeaders = headers
	m.lastBody = body
}

// LastSentHeaders returns a defensive copy of the last sent headers.
func (m *Mock) LastSentHeaders() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.lastSentHeaders)
}

// LastSentBody returns a defensive copy of the last sent body.
// bytes.Clone(nil) returns nil, preserving the "no body" signal.
func (m *Mock) LastSentBody() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return bytes.Clone(m.lastSentBody)
}

// SetLastSent stores sent headers and body for assertion testing.
func (m *Mock) SetLastSent(headers map[string]string, body []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastSentHeaders = headers
	m.lastSentBody = body
}

// LocalNegotiatedSDP returns the sticky LOCAL-side SDP body.
func (m *Mock) LocalNegotiatedSDP() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return bytes.Clone(m.localNegSDP)
}

// RemoteNegotiatedSDP returns the sticky REMOTE-side SDP body.
func (m *Mock) RemoteNegotiatedSDP() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return bytes.Clone(m.negotiatedSDP)
}

// SetNegotiatedSDP stores the remote-side negotiated SDP body for
// assertion testing. Legacy setter — aliases SetRemoteNegotiatedSDP.
func (m *Mock) SetNegotiatedSDP(sdp []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.negotiatedSDP = sdp
}

// SetLocalNegotiatedSDP primes the mock's LOCAL sticky SDP body for
// assertion testing.
func (m *Mock) SetLocalNegotiatedSDP(sdp []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.localNegSDP = sdp
}

// SetRemoteNegotiatedSDP primes the mock's REMOTE sticky SDP body.
func (m *Mock) SetRemoteNegotiatedSDP(sdp []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.negotiatedSDP = sdp
}

// SetRTPObserver is a no-op for the mock endpoint.
func (m *Mock) SetRTPObserver(_ RTPObserver) {}

// SetRTCPHandlers is a no-op for the mock endpoint.
func (m *Mock) SetRTCPHandlers(_, _ func(rtcp.Packet)) {}

// SetCapture is a no-op for the mock endpoint.
func (m *Mock) SetCapture(_ *capture.Writer) {}

// RTPSession returns nil for the mock endpoint.
func (m *Mock) RTPSession() *media.RTPSession { return nil }

// SetWebRTCState sets the state WebRTCState reports.
func (m *Mock) SetWebRTCState(st WebRTCState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.webrtc = st
}

func (m *Mock) WebRTCState() WebRTCState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.webrtc
}

func (m *Mock) AwaitMedia(context.Context) error { return nil }

func (m *Mock) SendDTMF(context.Context, string) error { return nil }

func (m *Mock) NegotiatedCodec() string { return "" }

// LastReceivedTransport returns an empty TransportContext for the mock endpoint.
func (m *Mock) LastReceivedTransport() TransportContext { return TransportContext{} }

// LastSentTransport returns an empty TransportContext for the mock endpoint.
func (m *Mock) LastSentTransport() TransportContext { return TransportContext{} }

// LastReceivedSTIR returns the most recent STIR/SHAKEN verification
// result set via SetLastReceivedSTIR. Returns nil if none was set —
// real Diago endpoints populate this on inbound INVITE; the Mock
// requires the test to inject the value explicitly so runner-level
// routing logic can be exercised without a full SIP stack.
func (m *Mock) LastReceivedSTIR() *types.STIRResult {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastReceivedSTIR
}

// SetLastRequestURI sets the Request-URI LastRequestURI reports.
func (m *Mock) SetLastRequestURI(sent bool, uri string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastURI == nil {
		m.lastURI = map[bool]string{}
	}
	m.lastURI[sent] = uri
}

// LastRequestURI returns the Request-URI set with SetLastRequestURI.
func (m *Mock) LastRequestURI(sent bool) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastURI[sent]
}

// SetLastReason sets the reason phrase LastReason reports.
func (m *Mock) SetLastReason(sent bool, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastReason == nil {
		m.lastReason = map[bool]string{}
	}
	m.lastReason[sent] = reason
}

// LastReason returns the reason phrase set with SetLastReason.
func (m *Mock) LastReason(sent bool) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastReason[sent]
}

// The mock writes no copies, counts nothing and tracks no media.
func (m *Mock) AwaitRetransmits()                           {}
func (m *Mock) CountCopies()                                {}
func (m *Mock) RequestCopies(RequestCopy) int               { return 0 }
func (m *Mock) LastRequestCopy(bool) RequestCopy            { return RequestCopy{} }
func (m *Mock) ResponseCopies(ResponseCopy) int             { return 0 }
func (m *Mock) LastResponseCopy(bool) ResponseCopy          { return ResponseCopy{} }
func (m *Mock) CommittedCodecs() []mediapkg.CodecPT         { return nil }
func (m *Mock) SRTPCounts() mediapkg.SRTPCounts             { return mediapkg.SRTPCounts{} }
func (m *Mock) AwaitAck(context.Context, RequestCopy) error { return nil }
func (m *Mock) TakeContinuity() (mediapkg.ContinuityWindow, bool) {
	return mediapkg.ContinuityWindow{}, false
}
func (m *Mock) TakeFrames(time.Time) (mediapkg.FramesWindow, bool) {
	return mediapkg.FramesWindow{}, false
}
func (m *Mock) MarkGap() {}
func (m *Mock) TakeGap(time.Time) (mediapkg.GapWindow, bool) {
	return mediapkg.GapWindow{}, false
}
func (m *Mock) SSRCSources() ([]mediapkg.SSRCCount, bool)     { return nil, false }
func (m *Mock) RTCPOnRTPPort() int64                          { return 0 }
func (m *Mock) AutoAnswered() []AutoAnswer                    { return nil }
func (m *Mock) AnswerOptions(int)                             {}
func (m *Mock) ClaimOptions(string) func()                    { return func() {} }
func (m *Mock) SentBy() string                                { return "" }
func (m *Mock) LastMessage() time.Time                        { return time.Time{} }
func (m *Mock) UnansweredSince(time.Time) bool                { return false }
func (m *Mock) AwaitFinal(context.Context, RequestCopy) error { return nil }

// SetLastReceivedSTIR injects a STIR verification result on the mock
// endpoint for use in runner tests.
func (m *Mock) SetLastReceivedSTIR(result *types.STIRResult) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastReceivedSTIR = result
}

// QueueResponse adds a step to the response channel, to be returned by Expect.
func (m *Mock) QueueResponse(step types.Step) {
	m.responses <- step
}

// Sent returns all steps that were passed to Send.
func (m *Mock) Sent() []types.Step {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]types.Step, len(m.sent))
	copy(out, m.sent)
	return out
}
