package endpoint

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo/sip"
	"github.com/pion/rtcp"

	"github.com/46labs/sipmaid/pkg/capture"
	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// Session is a per-call view of a shared Diago endpoint. It implements the
// Endpoint interface, scoping every call-bearing operation to its own call (c)
// rather than the endpoint's currentCall, so many concurrent calls can share
// one socket. The functional/1:1 path continues to drive the endpoint directly;
// the benchmark drives one Session per concurrent call.
//
// Media observer/capture slots remain endpoint-shared for now — the first
// concurrent benchmark runs signaling-only (media steps stripped), so those
// setters are not exercised per-session. Per-call media isolation is a
// follow-up.
type Session struct {
	d *Diago
	c *call
}

var _ Endpoint = (*Session)(nil)

// OpenCall creates a new call on the shared endpoint and returns a Session that
// drives it. name is the initial dialog name (as with SetDialog). The endpoint
// must already be Started.
func (d *Diago) OpenCall(name string) *Session {
	if name == "" {
		name = "default"
	}
	c := newCall()
	c.dialogs = dialog.NewManager()
	c.dialogs.Set(name)
	c.pendingTx = make(map[string]pendingTransaction)
	c.pendingInvites = make(map[*dialog.State]*sip.Request)
	c.inviteAckRouting = make(map[inviteAckKey]*dialog.State)
	// Per-call media session on an OS-assigned RTP port, mirroring Start.
	if d.mediaIP != nil {
		if ms, err := media.NewMediaSession(d.mediaIP, 0); err == nil {
			c.mediaSess = ms
		}
	}
	return &Session{d: d, c: c}
}

func (s *Session) Name() string { return s.d.name }

// Start is a no-op: the shared endpoint is already started and the session's
// call was created by OpenCall.
func (s *Session) Start(ctx context.Context, cfg types.Participant) error { return nil }

func (s *Session) Send(ctx context.Context, step types.Step) error {
	if step.Type == types.StepTypeResponse {
		return s.d.sendResponse(ctx, s.c, step)
	}
	return s.d.sendRequestOn(ctx, s.c, step)
}

func (s *Session) Expect(ctx context.Context, step types.Step, timeout time.Duration) (types.Step, error) {
	return s.d.expectOn(ctx, s.c, step, timeout)
}

func (s *Session) SetDialog(name string)          { s.c.dialogs.Set(name) }
func (s *Session) DialogManager() *dialog.Manager { return s.c.dialogs }

func (s *Session) MessageLog() []LoggedMessage {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	out := make([]LoggedMessage, len(s.c.msgLog))
	copy(out, s.c.msgLog)
	return out
}

func (s *Session) MarkConsumed(index int) {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	if index >= 0 && index < len(s.c.msgLog) {
		s.c.msgLog[index].Consumed = true
	}
}

func (s *Session) LastReceivedHeaders() map[string]string {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	return maps.Clone(s.c.lastHeaders)
}

func (s *Session) LastReceivedBody() []byte {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	return bytes.Clone(s.c.lastBody)
}

func (s *Session) LastSentHeaders() map[string]string {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	return maps.Clone(s.c.lastSentHeaders)
}

func (s *Session) LastSentBody() []byte {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	return bytes.Clone(s.c.lastSentBody)
}

func (s *Session) NegotiatedSDP() []byte {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	return bytes.Clone(s.c.negotiatedSDP)
}

func (s *Session) LocalNegotiatedSDP() []byte {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	return bytes.Clone(s.c.localNegotiatedSDP)
}

func (s *Session) RemoteNegotiatedSDP() []byte {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	return bytes.Clone(s.c.negotiatedSDP)
}

func (s *Session) LastReceivedSTIR() *types.STIRResult {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	return s.c.lastReceivedSTIR
}

// TLS transport state is connection-scoped (not per-call); delegate to the
// shared endpoint.
func (s *Session) LastReceivedTransport() TransportContext { return s.d.LastReceivedTransport() }
func (s *Session) LastSentTransport() TransportContext     { return s.d.LastSentTransport() }

func (s *Session) RtpReader() *media.RTPPacketReader {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	return s.c.rtpReader
}

func (s *Session) RtpWriter() *media.RTPPacketWriter {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	return s.c.rtpWriter
}

func (s *Session) PlayAudio(ctx context.Context, file string) error {
	s.d.mu.Lock()
	w := s.c.rtpWriter
	s.d.mu.Unlock()
	if w == nil {
		return fmt.Errorf("diago %q: RTP not initialized", s.d.name)
	}
	s.d.sendMu.Lock()
	defer s.d.sendMu.Unlock()
	return playWAVToRTP(ctx, file, w)
}

func (s *Session) RecordAudio(ctx context.Context, file string) error {
	s.d.mu.Lock()
	rw := s.c.rtpRW
	mSess := s.c.mediaSess
	s.d.mu.Unlock()
	if rw == nil {
		return fmt.Errorf("diago %q: RTP session not initialized", s.d.name)
	}
	cancel, err := startRecordRTP(ctx, file, rw, mSess)
	if err != nil {
		return err
	}
	s.c.recordCancel = cancel
	s.c.recordFile = file
	return nil
}

func (s *Session) StopRecording() (string, error) {
	if s.c.recordCancel != nil {
		s.c.recordCancel()
		s.c.recordCancel = nil
	}
	return s.c.recordFile, nil
}

// Media observer/RTCP/capture setters operate on the shared endpoint slots for
// now (see type doc). They are not exercised in the signaling-only benchmark.
func (s *Session) SetRTPObserver(obs RTPObserver) { s.d.SetRTPObserver(obs) }
func (s *Session) SetRTCPHandlers(onRead, onWrite func(rtcp.Packet)) {
	s.d.SetRTCPHandlers(onRead, onWrite)
}
func (s *Session) SetCapture(w *capture.Writer) { s.d.SetCapture(w) }
func (s *Session) RTPSession() *media.RTPSession {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	return s.c.rtpSess
}

// Stop tears down only this call: it deregisters the call's Call-ID and closes
// the call's media. The shared socket/UserAgent stays up for other sessions.
func (s *Session) Stop() error {
	s.d.mu.Lock()
	rtpS := s.c.rtpSess
	mediaS := s.c.mediaSess
	s.c.inviteAckRouting = nil
	s.d.mu.Unlock()

	if id := s.c.dialogs.Active(); id != nil {
		if cid := id.Identity().CallID; cid != "" {
			s.d.removeCall(cid)
		}
	}
	if rtpS != nil {
		_ = rtpS.Close()
	}
	if mediaS != nil {
		_ = mediaS.Close()
	}
	return nil
}
