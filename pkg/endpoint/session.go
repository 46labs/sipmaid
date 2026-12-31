package endpoint

import (
	"bytes"
	"context"
	"maps"
	"time"

	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo/sip"
	"github.com/pion/rtcp"

	"github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/capture"
	"github.com/46labs/sipmaid/pkg/dialog"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
)

// Session is the Endpoint implementation: one call (c) on a shared Diago,
// so many concurrent calls can share one socket. The functional path drives
// the Diago, which embeds the Session of its one call; the benchmark drives
// one Session per concurrent call.
//
// The media observer and capture slots are endpoint-shared: the concurrent
// benchmark runs signaling-only, so those setters are not exercised per
// session.
type Session struct {
	d *Diago
	c *call
}

// initCall returns fully-initialized per-call state on this endpoint: its own
// dialog manager, transaction tables, and (if the endpoint has a media IP) a
// media session on an OS-assigned RTP port. Mirrors the per-call setup Start
// does for currentCall.
func (d *Diago) initCall(name string, withMedia bool) *call {
	if name == "" {
		name = "default"
	}
	c := newCallQueue(sessionQueue)
	c.dialogs = dialog.NewManager()
	c.dialogs.Set(name)
	c.pendingTx = make(map[string][]pendingTransaction)
	c.pendingInvites = make(map[*dialog.State][]*sip.Request)
	c.inviteAckRouting = make(map[inviteAckKey]*dialog.State)
	// Media gating: bind an RTP socket only when the call actually carries
	// media. Signaling-only calls (the benchmark's unsampled bulk) skip it, so
	// they neither consume an ephemeral port pair nor attach an SDP offer —
	// which also keeps them out of the DUT's rtpengine path. See the
	// stress-scaling spec.
	if d.mediaIP != nil && withMedia {
		if ms, mux, err := d.newPlainMediaSession(); err == nil {
			c.wire = mux
			ms.ExternalIP = d.advMediaIP
			// codec= narrows the per-call offer the same way Start narrows
			// currentCall's; the attribute was validated at Start.
			if codecs, cerr := codecsFor(d.cfg.Codec); cerr == nil && codecs != nil {
				ms.Codecs = codecs
			}
			c.setMediaSession(ms)
		}
	}
	return c
}

// OpenCall creates a new client call on the shared endpoint and returns a
// Session that drives it. name is the initial dialog name (as with SetDialog).
// withMedia binds a per-call RTP socket and enables SDP offer/answer; pass
// false for signaling-only calls (the benchmark's unsampled bulk) to skip the
// media socket and send no-SDP INVITEs. The endpoint must already be Started.
func (d *Diago) OpenCall(name string, withMedia bool) *Session {
	return &Session{d: d, c: d.initCall(name, withMedia)}
}

// OnNewCall puts the endpoint in server mode: each inbound initial INVITE for
// an unregistered Call-ID server-creates a call and invokes fn (in a goroutine)
// with its Session. Set nil to leave server mode.
func (d *Diago) OnNewCall(fn func(*Session)) { d.onNewCall = fn }

// serverCreateCall builds and registers a call for an inbound initial INVITE
// the endpoint has no call for, then invokes the new-call handler with its
// Session. Returns the new call so the receive path routes the INVITE to it.
func (d *Diago) serverCreateCall(req *sip.Request) *call {
	// Server-side media gating: mirror the client. Bind media only when the
	// inbound INVITE actually carries an SDP offer; a no-SDP (signaling-only)
	// INVITE creates a media-less call, so the UAS side stays symmetric with
	// the UAC's sampling decision without threading a flag.
	c := d.initCall("default", len(sdpFromMessage(req.ContentType(), req.Body())) > 0)
	// Seed the call's numbers from the INVITE as received, so a responder driven
	// off this Session resolves {from}/{to} to its own leg's values.
	if from := req.From(); from != nil {
		c.initialFromUser = from.Address.User
	}
	if to := req.To(); to != nil {
		c.initialToUser = to.Address.User
	}
	if h := req.CallID(); h != nil {
		d.registerCall(h.Value(), c)
	}
	if d.onNewCall != nil {
		go d.onNewCall(&Session{d: d, c: c})
	}
	return c
}

// hasToTag reports whether a request carries a To-tag (i.e. it is in-dialog,
// not an initial request).
func hasToTag(req *sip.Request) bool {
	return tagOf(req.To()) != ""
}

// inboundDialog is the dialog an inbound request belongs to. An in-dialog
// request whose Call-ID is not the active dialog's resolves by Call-ID and
// tags, since the scenario may have moved to another dialog while the peer
// still sends on this one. Same-Call-ID requests keep the active dialog, so
// fork-branch selection is unchanged.
func inboundDialog(dialogs *dialog.Manager, req *sip.Request) *dialog.State {
	active := dialogs.Active()
	callID := msgCallID(req)
	if !hasToTag(req) || (active != nil && active.Identity().CallID == callID) {
		return active
	}
	if owner, ok := dialogs.ByMessage(callID, tagOf(req.To()), tagOf(req.From())); ok {
		return owner
	}
	return active
}

func (s *Session) Name() string { return s.d.name }

// RequestCopies reports how many times the request reached the transport on
// this session's call.
func (s *Session) RequestCopies(key RequestCopy) int { return s.c.requestCopies(key) }

// AwaitRetransmits gives the far end T1 after this call's last copy.
func (s *Session) AwaitRetransmits() { s.c.awaitRetransmits() }

// CountCopies turns on arrival counting on the shared endpoint.
func (s *Session) CountCopies() { s.d.CountCopies() }

// LastRequestCopy returns the identity of the last request this session's
// call sent (sent=true) or received.
func (s *Session) LastRequestCopy(sent bool) RequestCopy { return s.c.lastRequestCopy(sent) }

// AwaitAck waits until this session's call has handled the ACK key.
func (s *Session) AwaitAck(ctx context.Context, key RequestCopy) error {
	return s.c.awaitAck(ctx, key)
}

// ResponseCopies reports how many times the response reached the transport
// on this session's call.
func (s *Session) ResponseCopies(key ResponseCopy) int { return s.c.responseCopies(key) }

// LastResponseCopy returns the identity of the last response this session's
// call sent (sent=true) or received.
func (s *Session) LastResponseCopy(sent bool) ResponseCopy { return s.c.lastResponseCopy(sent) }

// CommittedCodecs returns this session's call's committed negotiated codecs.
func (s *Session) CommittedCodecs() []mediapkg.CodecPT { return s.c.committedCodecs() }

func (s *Session) RTCPOnRTPPort() int64 { return s.c.rtcpOnRTPPort() }

func (s *Session) SRTPCounts() mediapkg.SRTPCounts { return s.c.srtpCounts() }

func (s *Session) TakeContinuity() (mediapkg.ContinuityWindow, bool) { return s.c.takeContinuity() }

// TakeFrames returns the frames_in_order window of this session's call.
func (s *Session) TakeFrames(end time.Time) (mediapkg.FramesWindow, bool) {
	return s.c.takeFrames(s.d != nil && s.d.trackFrames.Load(), end)
}

// MarkGap opens the call's rtp_max_gap window; TakeGap closes it at end.
func (s *Session) MarkGap() { s.c.markGap() }

func (s *Session) TakeGap(end time.Time) (mediapkg.GapWindow, bool) { return s.c.takeGap(end) }

// SSRCSources returns every SSRC this session's call received.
func (s *Session) SSRCSources() ([]mediapkg.SSRCCount, bool) { return s.c.ssrcSources() }

// LastRequestURI returns the Request-URI of the last request this session's
// call sent (sent=true) or received.
func (s *Session) LastRequestURI(sent bool) string { return s.c.lastRequestURI(sent) }

// LastReason returns the reason phrase of the last response this session's
// call sent (sent=true) or received.
func (s *Session) LastReason(sent bool) string { return s.c.lastReason(sent) }

// AutoAnswered lists the call's refreshes and OPTIONS answered without a
// step, once those in flight have their outcome.
func (s *Session) AutoAnswered() []AutoAnswer { return s.d.autoAnswered(s.c) }

// AwaitFinal blocks until a final response arrived for the request req
// identifies, or ctx ends.
func (s *Session) AwaitFinal(ctx context.Context, req RequestCopy) error {
	return s.c.awaitFinal(ctx, req)
}

// LastMessage is when the call last logged a SIP message, sent or received.
func (s *Session) LastMessage() time.Time {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return s.c.lastLogged
}

// UnansweredSince reports whether a request received at t or later still
// waits for a step to answer it.
func (s *Session) UnansweredSince(t time.Time) bool {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	for _, stack := range s.c.pendingTx {
		for _, pt := range stack {
			if !pt.received.Before(t) {
				return true
			}
		}
	}
	return false
}

// InitialInviteUsers returns the From/To user parts of the INVITE that
// server-created this call. Both are empty for a client-created call.
func (s *Session) InitialInviteUsers() (from, to string) {
	return s.c.initialFromUser, s.c.initialToUser
}

// HasMedia reports whether the call has a media session (ErrMediaDisabled).
func (s *Session) HasMedia() bool { return s.c.mediaSession() != nil }

// Start is a no-op: the shared endpoint is already started and the session's
// call was created by OpenCall.
func (s *Session) Start(ctx context.Context, cfg types.Participant) error { return nil }

func (s *Session) Send(ctx context.Context, step types.Step) error {
	if step.Retransmit {
		return s.d.resendOn(ctx, s.c, step)
	}
	return s.d.sentBy(s.c, step, func() error {
		if step.Type == types.StepTypeResponse {
			return s.d.sendResponse(ctx, s.c, step)
		}
		return s.d.sendRequestOn(ctx, s.c, step)
	})
}

func (s *Session) Expect(ctx context.Context, step types.Step, timeout time.Duration) (types.Step, error) {
	if step.Retransmit {
		return s.d.expectRepeatOn(ctx, s.c, step, timeout)
	}
	return s.d.expectOn(ctx, s.c, step, timeout)
}

func (s *Session) SetDialog(name string)          { s.c.dialogs.Set(name) }
func (s *Session) DialogManager() *dialog.Manager { return s.c.dialogs }

func (s *Session) MessageLog() []LoggedMessage {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	out := make([]LoggedMessage, len(s.c.msgLog))
	copy(out, s.c.msgLog)
	return out
}

func (s *Session) MarkConsumed(index int) {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	if index >= 0 && index < len(s.c.msgLog) {
		s.c.msgLog[index].Consumed = true
	}
}

func (s *Session) LastReceivedHeaders() map[string]string {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return maps.Clone(s.c.lastHeaders)
}

func (s *Session) LastReceivedBody() []byte {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return bytes.Clone(s.c.lastBody)
}

func (s *Session) LastSentHeaders() map[string]string {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return maps.Clone(s.c.lastSentHeaders)
}

func (s *Session) LastSentBody() []byte {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return bytes.Clone(s.c.lastSentBody)
}

func (s *Session) LocalNegotiatedSDP() []byte {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return bytes.Clone(s.c.localNegotiatedSDP)
}

func (s *Session) RemoteNegotiatedSDP() []byte {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return bytes.Clone(s.c.negotiatedSDP)
}

// LastReceivedSTIR returns a copy of the last Identity verification result,
// nil before one; the call keeps its own.
func (s *Session) LastReceivedSTIR() *types.STIRResult {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	if s.c.lastReceivedSTIR == nil {
		return nil
	}
	cp := *s.c.lastReceivedSTIR
	return &cp
}

func (s *Session) LastReceivedTransport() TransportContext { return s.d.transportOf(s.c, false) }
func (s *Session) LastSentTransport() TransportContext     { return s.d.transportOf(s.c, true) }

func (s *Session) RtpReader() *media.RTPPacketReader { return s.c.media.load().reader }

func (s *Session) ReceiveRTP() func() { return s.c.media.inbox.window() }

func (s *Session) RtpWriter() *media.RTPPacketWriter { return s.c.media.load().writer }

func (s *Session) PlayAudio(ctx context.Context, file string, p audio.Playback) error {
	return s.d.playAudio(ctx, s.c, file, p)
}

func (s *Session) NegotiatedCodec() string { return negotiatedCodec(s.c) }

// RecordAudio starts recording the call's received RTP to a WAV file, once
// the media is armed; StopRecording ends it.
func (s *Session) RecordAudio(ctx context.Context, file string) error {
	if err := s.d.awaitWebRTC(ctx, s.c); err != nil {
		return err
	}
	return s.d.recordAudio(ctx, s.c, file)
}

func (s *Session) StopRecording() (string, error) {
	if s.c.recordCancel != nil {
		s.c.recordCancel()
		s.c.recordCancel = nil
	}
	return s.c.recordFile, nil
}

// SetRTPObserver installs obs as this call's RTP observer, alongside the
// endpoint's capture, and swaps it into an armed packet path. Nil removes it.
func (s *Session) SetRTPObserver(obs RTPObserver) {
	s.c.mu.Lock()
	s.c.observer = obs
	s.c.observerSince = time.Now()
	s.c.mu.Unlock()
	s.d.refreshObserver(s.c)
}

// SetRTCPHandlers installs this call's RTCP handlers, alongside the
// endpoint's capture. Nil clears one.
func (s *Session) SetRTCPHandlers(onRead, onWrite func(rtcp.Packet)) {
	s.d.mu.Lock()
	s.c.externalRTCPRead = onRead
	s.c.externalRTCPWrite = onWrite
	s.d.mu.Unlock()
}

func (s *Session) SetCapture(w *capture.Writer)  { s.d.SetCapture(w) }
func (s *Session) RTPSession() *media.RTPSession { return s.c.media.load().rtp }

// WebRTCState is always zero here: the validator refuses media=webrtc in
// benchmark runs, which are the only users of Session.
func (s *Session) WebRTCState() WebRTCState { return webrtcState(s.c) }

func (s *Session) AwaitMedia(ctx context.Context) error { return s.d.awaitWebRTC(ctx, s.c) }

func (s *Session) SendDTMF(ctx context.Context, digits string) error {
	return s.d.sendDTMF(ctx, s.c, digits)
}

// Stop tears down only this call: it deregisters the call's Call-ID and closes
// the call's media. The shared socket/UserAgent stays up for other sessions.
func (s *Session) Stop() error {
	s.c.mu.Lock()
	s.c.inviteAckRouting = nil
	s.c.mu.Unlock()

	if id := s.c.dialogs.Active(); id != nil {
		if cid := id.Identity().CallID; cid != "" {
			s.d.removeCall(cid)
		}
	}
	s.c.closeMedia()
	return nil
}
