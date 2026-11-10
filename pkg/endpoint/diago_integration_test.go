package endpoint

import (
	"context"
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/require"

	sipaudio "github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

func TestDiagoUACInviteUAS(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      uasAddr,
		Transport: "udp",
	})
	if err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	err = uac.Start(ctx, types.Participant{
		Name:      "UAC",
		Bind:      uacAddr,
		Transport: "udp",
	})
	if err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// 3. UAC sends INVITE to UAS
	t.Log("UAC sending INVITE")
	err = uac.Send(ctx, types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "INVITE",
		Type:   types.StepTypeSend,
	})
	if err != nil {
		t.Fatalf("UAC send INVITE: %v", err)
	}

	// 4. UAS expects INVITE
	t.Log("UAS expecting INVITE")
	got, err := uas.Expect(ctx, types.Step{
		Method: "INVITE",
		Type:   types.StepTypeSend,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	if got.Method != "INVITE" {
		t.Fatalf("UAS expected INVITE, got %q", got.Method)
	}
	t.Logf("UAS received: %s", got.Method)

	// 5. UAS sends 200 OK response
	t.Log("UAS sending 200 OK")
	err = uas.Send(ctx, types.Step{
		From:       "UAS",
		To:         "UAC",
		StatusCode: 200,
		Method:     "OK",
		Type:       types.StepTypeResponse,
	})
	if err != nil {
		t.Fatalf("UAS send 200 OK: %v", err)
	}

	// 6. UAC expects 200 OK
	t.Log("UAC expecting 200 OK")
	got, err = uac.Expect(ctx, types.Step{
		StatusCode: 200,
		Type:       types.StepTypeResponse,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}
	if got.StatusCode != 200 {
		t.Fatalf("UAC expected 200, got %d", got.StatusCode)
	}
	t.Logf("UAC received: %d %s", got.StatusCode, got.Method)

	// 7. UAC sends ACK (stateless)
	t.Log("UAC sending ACK")
	err = uac.Send(ctx, types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "ACK",
		Type:   types.StepTypeSend,
	})
	if err != nil {
		t.Fatalf("UAC send ACK: %v", err)
	}

	// Wait for the ACK to arrive.
	if _, err := uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect ACK: %v", err)
	}

	// 8. UAC sends BYE
	t.Log("UAC sending BYE")
	err = uac.Send(ctx, types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "BYE",
		Type:   types.StepTypeSend,
	})
	if err != nil {
		t.Fatalf("UAC send BYE: %v", err)
	}

	// 9. UAS expects BYE
	t.Log("UAS expecting BYE")
	got, err = uas.Expect(ctx, types.Step{
		Method: "BYE",
		Type:   types.StepTypeSend,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAS expect BYE: %v", err)
	}
	if got.Method != "BYE" {
		t.Fatalf("UAS expected BYE, got %q", got.Method)
	}
	t.Logf("UAS received: %s", got.Method)

	// 10. UAS sends 200 OK
	t.Log("UAS sending 200 OK for BYE")
	err = uas.Send(ctx, types.Step{
		From:       "UAS",
		To:         "UAC",
		StatusCode: 200,
		Method:     "OK",
		Type:       types.StepTypeResponse,
	})
	if err != nil {
		t.Fatalf("UAS send 200 OK for BYE: %v", err)
	}

	// 11. UAC expects 200 OK
	t.Log("UAC expecting 200 OK for BYE")
	got, err = uac.Expect(ctx, types.Step{
		StatusCode: 200,
		Type:       types.StepTypeResponse,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAC expect 200 for BYE: %v", err)
	}
	if got.StatusCode != 200 {
		t.Fatalf("UAC expected 200, got %d", got.StatusCode)
	}
	t.Logf("UAC received: %d %s", got.StatusCode, got.Method)

	t.Log("Full INVITE/200/ACK/BYE/200 flow completed successfully")
}

func TestDiagoSDPExchange(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      uasAddr,
		Transport: "udp",
	})
	if err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	// Verify media session was created on start.
	if uas.currentCall.mediaSession() == nil {
		t.Fatal("UAS mediaSess is nil after Start")
	}
	t.Logf("UAS media session created, local RTP addr: %s", uas.currentCall.mediaSession().Laddr.String())

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	err = uac.Start(ctx, types.Participant{
		Name:      "UAC",
		Bind:      uacAddr,
		Transport: "udp",
	})
	if err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	if uac.currentCall.mediaSession() == nil {
		t.Fatal("UAC mediaSess is nil after Start")
	}
	t.Logf("UAC media session created, local RTP addr: %s", uac.currentCall.mediaSession().Laddr.String())

	// 3. UAC sends INVITE (with SDP offer) to UAS
	t.Log("UAC sending INVITE with SDP")
	err = uac.Send(ctx, types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "INVITE",
		Type:   types.StepTypeSend,
	})
	if err != nil {
		t.Fatalf("UAC send INVITE: %v", err)
	}

	// 4. UAS expects INVITE — SDP from INVITE is parsed in matchMsg
	t.Log("UAS expecting INVITE")
	got, err := uas.Expect(ctx, types.Step{
		Method: "INVITE",
		Type:   types.StepTypeSend,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	if got.Method != "INVITE" {
		t.Fatalf("UAS expected INVITE, got %q", got.Method)
	}

	// After receiving INVITE with SDP, UAS should have remote address set.
	if uas.currentCall.mediaSession().Raddr.IP == nil {
		t.Fatal("UAS mediaSess.Raddr is nil after receiving INVITE with SDP")
	}
	t.Logf("UAS remote RTP addr from INVITE SDP: %s", uas.currentCall.mediaSession().Raddr.String())

	// 5. UAS sends 200 OK (with SDP answer)
	t.Log("UAS sending 200 OK with SDP")
	err = uas.Send(ctx, types.Step{
		From:       "UAS",
		To:         "UAC",
		StatusCode: 200,
		Method:     "OK",
		Type:       types.StepTypeResponse,
	})
	if err != nil {
		t.Fatalf("UAS send 200 OK: %v", err)
	}

	// 6. UAC expects 200 OK — SDP from 200 OK is parsed in matchMsg
	t.Log("UAC expecting 200 OK")
	got, err = uac.Expect(ctx, types.Step{
		StatusCode: 200,
		Type:       types.StepTypeResponse,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}
	if got.StatusCode != 200 {
		t.Fatalf("UAC expected 200, got %d", got.StatusCode)
	}

	// After receiving 200 OK with SDP, UAC should have remote address set.
	if uac.currentCall.mediaSession().Raddr.IP == nil {
		t.Fatal("UAC mediaSess.Raddr is nil after receiving 200 OK with SDP")
	}
	t.Logf("UAC remote RTP addr from 200 OK SDP: %s", uac.currentCall.mediaSession().Raddr.String())

	// 7. UAC sends ACK — this triggers initRTP on UAC side
	t.Log("UAC sending ACK")
	err = uac.Send(ctx, types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "ACK",
		Type:   types.StepTypeSend,
	})
	if err != nil {
		t.Fatalf("UAC send ACK: %v", err)
	}

	// Wait for UAS to receive the ACK and initialize RTP.
	awaitRTPReady(t, uac, uas)

	// Verify both endpoints have RTP writer initialized after ACK.
	if !uac.RTPReady() {
		t.Fatal("UAC RTP not ready after sending ACK")
	}
	t.Log("UAC RTP initialized")

	if !uas.RTPReady() {
		t.Fatal("UAS RTP not ready after receiving ACK")
	}
	t.Log("UAS RTP initialized")

	// 8. Clean teardown: BYE / 200
	t.Log("UAC sending BYE")
	err = uac.Send(ctx, types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "BYE",
		Type:   types.StepTypeSend,
	})
	if err != nil {
		t.Fatalf("UAC send BYE: %v", err)
	}

	t.Log("UAS expecting BYE")
	got, err = uas.Expect(ctx, types.Step{
		Method: "BYE",
		Type:   types.StepTypeSend,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAS expect BYE: %v", err)
	}
	if got.Method != "BYE" {
		t.Fatalf("UAS expected BYE, got %q", got.Method)
	}

	t.Log("UAS sending 200 OK for BYE")
	err = uas.Send(ctx, types.Step{
		From:       "UAS",
		To:         "UAC",
		StatusCode: 200,
		Method:     "OK",
		Type:       types.StepTypeResponse,
	})
	if err != nil {
		t.Fatalf("UAS send 200 OK for BYE: %v", err)
	}

	t.Log("UAC expecting 200 OK for BYE")
	got, err = uac.Expect(ctx, types.Step{
		StatusCode: 200,
		Type:       types.StepTypeResponse,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAC expect 200 for BYE: %v", err)
	}
	if got.StatusCode != 200 {
		t.Fatalf("UAC expected 200, got %d", got.StatusCode)
	}

	t.Log("SDP exchange and RTP initialization verified successfully")
}

func TestDiagoMediaPlayback(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	recFile := filepath.Join(t.TempDir(), "rec.wav")

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      uasAddr,
		Transport: "udp",
	})
	if err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	err = uac.Start(ctx, types.Participant{
		Name:      "UAC",
		Bind:      uacAddr,
		Transport: "udp",
	})
	if err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// 3. INVITE / 200 OK / ACK flow to set up RTP
	t.Log("UAC sending INVITE")
	err = uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
	})
	if err != nil {
		t.Fatalf("UAC send INVITE: %v", err)
	}

	t.Log("UAS expecting INVITE")
	_, err = uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	t.Log("UAS sending 200 OK")
	err = uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	})
	if err != nil {
		t.Fatalf("UAS send 200 OK: %v", err)
	}

	t.Log("UAC expecting 200 OK")
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}

	t.Log("UAC sending ACK")
	err = uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend,
	})
	if err != nil {
		t.Fatalf("UAC send ACK: %v", err)
	}

	// Wait for the ACK to arrive and RTP to initialize on both sides.
	awaitRTPReady(t, uac, uas)

	if !uac.RTPReady() {
		t.Fatal("UAC RTP not ready after ACK")
	}
	if !uas.RTPReady() {
		t.Fatal("UAS RTP not ready after ACK")
	}

	// Count what the UAC writes and what the UAS recorder reads.
	uacPT, uasPT := newPTCounter(), newPTCounter()
	uac.SetRTPObserver(uacPT)
	uas.SetRTPObserver(uasPT)

	// 4. Start recording on UAS
	t.Log("UAS starting recording")
	err = uas.RecordAudio(ctx, recFile)
	if err != nil {
		t.Fatalf("UAS RecordAudio: %v", err)
	}

	// 5. Play audio from UAC
	t.Log("UAC playing reference.wav")
	err = uac.PlayAudio(ctx, "../../audio/reference.wav", sipaudio.Playback{})
	if err != nil {
		t.Fatalf("UAC PlayAudio: %v", err)
	}

	// 6. Wait for the last packets to arrive, then stop recording
	require.Eventually(t, func() bool {
		_, wrote := uacPT.totals()
		read, _ := uasPT.totals()
		return read >= wrote
	}, 5*time.Second, 5*time.Millisecond, "the UAS read every packet the UAC wrote")

	t.Log("UAS stopping recording")
	outFile, err := uas.StopRecording()
	if err != nil {
		t.Fatalf("UAS StopRecording: %v", err)
	}
	t.Logf("Recording saved to: %s", outFile)

	// 7. Verify recording file exists and has substantial content
	info, err := os.Stat(outFile)
	if err != nil {
		t.Fatalf("stat recording file: %v", err)
	}
	t.Logf("Recording file size: %d bytes", info.Size())
	if info.Size() < 1000 {
		t.Fatalf("recording file too small: %d bytes (expected > 1000)", info.Size())
	}

	// 8. Clean teardown: BYE / 200
	t.Log("UAC sending BYE")
	err = uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend,
	})
	if err != nil {
		t.Fatalf("UAC send BYE: %v", err)
	}

	_, err = uas.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAS expect BYE: %v", err)
	}

	err = uas.Send(ctx, types.Step{
		From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	})
	if err != nil {
		t.Fatalf("UAS send 200 OK for BYE: %v", err)
	}

	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAC expect 200 for BYE: %v", err)
	}

	// 9. Clean up temp file
	_ = os.Remove(recFile)

	t.Log("Media playback and recording test completed successfully")
}

// TestDiagoFSMTransitionsThroughCallFlow pins the Round 8 contract: the
// UAC-side dialog FSM advances Phase as the call flow progresses. Without
// the Round 8 event-wiring, the FSM stayed at PhaseInit forever (the
// transition map was defined but Transition() was never called).
func TestDiagoFSMTransitionsThroughCallFlow(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS-fsm")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-fsm" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS-fsm", Bind: uasAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC-fsm")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-fsm" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC-fsm", Bind: uacAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// Pre-INVITE: UAC's active dialog should be at PhaseInit.
	if got := uac.DialogManager().Active().CurrentPhase(); got != dialog.PhaseInit {
		t.Fatalf("pre-INVITE phase: got %q, want %q", got, dialog.PhaseInit)
	}

	// UAC sends INVITE → expect transition to PhaseDialing.
	if err := uac.Send(ctx, types.Step{
		From: "UAC-fsm", To: "UAS-fsm", Method: "INVITE", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("send INVITE: %v", err)
	}
	if got := uac.DialogManager().Active().CurrentPhase(); got != dialog.PhaseDialing {
		t.Fatalf("post-INVITE-sent phase: got %q, want %q", got, dialog.PhaseDialing)
	}

	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	// UAS responds 200 OK; UAC transitions to PhaseAnswering (pre-ACK).
	if err := uas.Send(ctx, types.Step{
		From: "UAS-fsm", To: "UAC-fsm", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}); err != nil {
		t.Fatalf("UAS send 200: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 3*time.Second); err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}
	awaitPhase(ctx, uac.DialogManager().Active(), dialog.PhaseAnswering)
	if got := uac.DialogManager().Active().CurrentPhase(); got != dialog.PhaseAnswering {
		t.Fatalf("post-200 phase: got %q, want %q (cluster 1 FSM expansion: 2xx receipt lands in Answering until ACK is sent)", got, dialog.PhaseAnswering)
	}

	// UAC sends ACK → Answering → PhaseAnswered.
	if err := uac.Send(ctx, types.Step{
		From: "UAC-fsm", To: "UAS-fsm", Method: "ACK", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("UAC send ACK: %v", err)
	}
	if got := uac.DialogManager().Active().CurrentPhase(); got != dialog.PhaseAnswered {
		t.Fatalf("post-ACK phase: got %q, want %q (ACK send completes Answering → Answered)", got, dialog.PhaseAnswered)
	}

	// Quick BYE flow: UAC sends BYE → PhaseEnding; UAS 200 OK → PhaseTerminated.
	if err := uac.Send(ctx, types.Step{
		From: "UAC-fsm", To: "UAS-fsm", Method: "BYE", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("UAC send BYE: %v", err)
	}
	if got := uac.DialogManager().Active().CurrentPhase(); got != dialog.PhaseEnding {
		t.Fatalf("post-BYE-sent phase: got %q, want %q (renamed from Terminating to Ending in cluster 1)", got, dialog.PhaseEnding)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect BYE: %v", err)
	}
	if err := uas.Send(ctx, types.Step{
		From: "UAS-fsm", To: "UAC-fsm", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}); err != nil {
		t.Fatalf("UAS send 200 to BYE: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 3*time.Second); err != nil {
		t.Fatalf("UAC expect 200 to BYE: %v", err)
	}
	awaitPhase(ctx, uac.DialogManager().Active(), dialog.PhaseTerminated)
	if got := uac.DialogManager().Active().CurrentPhase(); got != dialog.PhaseTerminated {
		t.Fatalf("post-200-to-BYE phase: got %q, want %q", got, dialog.PhaseTerminated)
	}

	// Verify PhaseHistory captures the progression.
	got := uac.DialogManager().Active().History()
	want := []dialog.Phase{dialog.PhaseInit, dialog.PhaseDialing, dialog.PhaseAnswering, dialog.PhaseAnswered, dialog.PhaseEnding, dialog.PhaseTerminated}
	if len(got) != len(want) {
		t.Fatalf("PhaseHistory length: got %d (%v), want %d (%v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("PhaseHistory[%d]: got %q, want %q (full: %v)", i, got[i], want[i], got)
		}
	}
}

// TestDiagoUASFSMTransitionsThroughCallFlow pins the Round 12 UAS-side
// FSM wiring: a full INVITE/200/ACK/BYE/200 cycle through real UDP
// loopback sockets must advance the UAS dialog through
// Init → Ringing → Answered → Terminating → Terminated, mirroring the
// UAC progression but using the receive-side event set
// (InviteReceived / AnswerSent / ByeReceived / ByeOKSent).
func TestDiagoUASFSMTransitionsThroughCallFlow(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS-uasfsm")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-uasfsm" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS-uasfsm", Bind: uasAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC-uasfsm")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-uasfsm" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC-uasfsm", Bind: uacAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// UAS pre-INVITE: PhaseInit.
	if got := uas.DialogManager().Active().CurrentPhase(); got != dialog.PhaseInit {
		t.Fatalf("UAS pre-INVITE phase: got %q, want %q", got, dialog.PhaseInit)
	}

	if err := uac.Send(ctx, types.Step{
		From: "UAC-uasfsm", To: "UAS-uasfsm", Method: "INVITE", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("send INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	// After INVITE receipt: UAS should be Ringing.
	if got := uas.DialogManager().Active().CurrentPhase(); got != dialog.PhaseRinging {
		t.Fatalf("UAS post-INVITE phase: got %q, want %q", got, dialog.PhaseRinging)
	}

	if err := uas.Send(ctx, types.Step{
		From: "UAS-uasfsm", To: "UAC-uasfsm", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}); err != nil {
		t.Fatalf("UAS send 200: %v", err)
	}
	// After sending 200: UAS in Answering until ACK arrives (cluster 1 FSM expansion).
	if got := uas.DialogManager().Active().CurrentPhase(); got != dialog.PhaseAnswering {
		t.Fatalf("UAS post-200 phase: got %q, want %q (Answering until ACK)", got, dialog.PhaseAnswering)
	}

	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 3*time.Second); err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}
	if err := uac.Send(ctx, types.Step{
		From: "UAC-uasfsm", To: "UAS-uasfsm", Method: "ACK", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("UAC send ACK: %v", err)
	}
	// Wait for the ACK to land at UAS and fire EventAckReceived.
	awaitPhase(ctx, uas.DialogManager().Active(), dialog.PhaseAnswered)
	if got := uas.DialogManager().Active().CurrentPhase(); got != dialog.PhaseAnswered {
		t.Fatalf("UAS post-ACK phase: got %q, want %q (ACK receipt completes Answering → Answered)", got, dialog.PhaseAnswered)
	}

	// UAC initiates the BYE; UAS should observe and advance to Ending.
	if err := uac.Send(ctx, types.Step{
		From: "UAC-uasfsm", To: "UAS-uasfsm", Method: "BYE", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("UAC send BYE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect BYE: %v", err)
	}
	if got := uas.DialogManager().Active().CurrentPhase(); got != dialog.PhaseEnding {
		t.Fatalf("UAS post-BYE phase: got %q, want %q (renamed from Terminating to Ending)", got, dialog.PhaseEnding)
	}

	if err := uas.Send(ctx, types.Step{
		From: "UAS-uasfsm", To: "UAC-uasfsm", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}); err != nil {
		t.Fatalf("UAS send 200 to BYE: %v", err)
	}
	if got := uas.DialogManager().Active().CurrentPhase(); got != dialog.PhaseTerminated {
		t.Fatalf("UAS post-200-to-BYE phase: got %q, want %q", got, dialog.PhaseTerminated)
	}

	// PhaseHistory captures the full UAS progression.
	got := uas.DialogManager().Active().History()
	want := []dialog.Phase{dialog.PhaseInit, dialog.PhaseRinging, dialog.PhaseAnswering, dialog.PhaseAnswered, dialog.PhaseEnding, dialog.PhaseTerminated}
	if len(got) != len(want) {
		t.Fatalf("UAS PhaseHistory length: got %d (%v), want %d (%v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("UAS PhaseHistory[%d]: got %q, want %q (full: %v)", i, got[i], want[i], got)
		}
	}
}

// TestDiagoUASFSMEventsRouteToOriginatingDialog pins the Round 12 UAS-side
// dialog-capture invariant: blockingHandler captures the active dialog at
// REQUEST RECEIPT time. If the test switches the active dialog between
// INVITE receipt and 200 OK send, the FSM events for the response side
// (EventAnswerSent in this case) must land on the originating dialog —
// not whichever dialog happens to be active at sendResponse time.
//
// This is the receive-side counterpart of TestDiagoFSMEventsRouteToOriginatingDialog
// (UAC client-tx side, Round 8).
func TestDiagoUASFSMEventsRouteToOriginatingDialog(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS-route2")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-route2" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS-route2", Bind: uasAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC-route2")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-route2" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC-route2", Bind: uacAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// UAC sends INVITE; UAS will receive it on default dialog.
	if err := uac.Send(ctx, types.Step{
		From: "UAC-route2", To: "UAS-route2", Method: "INVITE", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("send INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	// After INVITE receipt, UAS default dialog is Ringing.
	if got := uas.DialogManager().Get("default").CurrentPhase(); got != dialog.PhaseRinging {
		t.Fatalf("UAS default post-INVITE phase: got %q, want %q", got, dialog.PhaseRinging)
	}

	// Switch UAS to a new dialog BEFORE sending the 200 OK. If the
	// response-side event fire looked up Active() at send time, the
	// EventAnswerSent would land on "transfer" instead of "default".
	uas.SetDialog("transfer")
	if got := uas.DialogManager().Active().Name; got != "transfer" {
		t.Fatalf("expected active dialog to be 'transfer', got %q", got)
	}

	if err := uas.Send(ctx, types.Step{
		From: "UAS-route2", To: "UAC-route2", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}); err != nil {
		t.Fatalf("UAS send 200: %v", err)
	}

	// default dialog (the originating one) must have advanced to
	// Answering (cluster 1 FSM expansion — 2xx sent goes to
	// Answering until ACK arrives).
	if got := uas.DialogManager().Get("default").CurrentPhase(); got != dialog.PhaseAnswering {
		t.Fatalf("UAS default post-200 phase: got %q, want %q (EventAnswerSent misrouted?)",
			got, dialog.PhaseAnswering)
	}
	// transfer dialog must remain at Init — event must NOT have been misrouted.
	if got := uas.DialogManager().Get("transfer").CurrentPhase(); got != dialog.PhaseInit {
		t.Fatalf("UAS transfer post-200 phase: got %q, want %q (event misrouted)",
			got, dialog.PhaseInit)
	}
}

// TestDiagoFSMEventsRouteToOriginatingDialog pins the Round 8 dialog-capture
// fix. Before this fix, the response goroutine fired FSM events on
// dialogs.Active() at callback time. If a test switched to a different
// dialog (via SetDialog) between sending the request and receiving the
// response, the event would land on the WRONG dialog. This test sets up
// that exact race and asserts the originating dialog gets the event.
func TestDiagoFSMEventsRouteToOriginatingDialog(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS-route")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC-route" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS-route", Bind: uasAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC-route")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS-route" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC-route", Bind: uacAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// UAC sends INVITE on the default dialog.
	if err := uac.Send(ctx, types.Step{
		From: "UAC-route", To: "UAS-route", Method: "INVITE", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("send INVITE: %v", err)
	}

	// Immediately switch the active dialog. If the response goroutine
	// looked up Active() at callback time, EventAnswered would land on
	// "consult" instead of "default".
	uac.SetDialog("consult")
	if got := uac.DialogManager().Active().Name; got != "consult" {
		t.Fatalf("expected active dialog to be 'consult', got %q", got)
	}

	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	if err := uas.Send(ctx, types.Step{
		From: "UAS-route", To: "UAC-route", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse,
	}); err != nil {
		t.Fatalf("UAS send 200: %v", err)
	}
	if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 3*time.Second); err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}

	// The originating "default" dialog must have advanced to Answered AND
	// captured the 2xx-derived dialog metadata (RemoteTag, RemoteURI,
	// Established). All of these must route to the ORIGINATING dialog, not
	// the currently-active one.
	defaultDS := uac.DialogManager().Get("default")
	if defaultDS == nil {
		t.Fatalf("default dialog missing")
	}
	awaitPhase(ctx, defaultDS, dialog.PhaseAnswering)
	// Cluster 1 FSM expansion: 2xx received goes to Answering until
	// ACK is sent. This test exercises the response-side routing
	// (UAC observes the 200 OK), not the ACK round-trip.
	if got := defaultDS.CurrentPhase(); got != dialog.PhaseAnswering {
		t.Fatalf("originating dialog phase: got %q, want %q (event routed to wrong dialog?)",
			got, dialog.PhaseAnswering)
	}
	if !defaultDS.Identity().Established {
		t.Fatalf("originating dialog Established: got false, want true (captureDialogState misrouted?)")
	}
	if defaultDS.Identity().RemoteTag == "" {
		t.Fatalf("originating dialog RemoteTag: got empty, want non-empty (captureDialogState misrouted?)")
	}
	if defaultDS.Identity().RemoteURI == "" {
		t.Fatalf("originating dialog RemoteURI: got empty, want non-empty (captureDialogState misrouted?)")
	}
	if defaultDS.Identity().LocalTag == "" {
		t.Fatalf("originating dialog LocalTag: got empty, want non-empty (captureDialogState misrouted?)")
	}
	// RouteSet may legitimately be empty if no Record-Route headers were
	// present in the 200 OK (no intermediate proxy). For this loopback
	// test the UAS does not record-route, so RouteSet stays empty. The
	// assertion below pins that no spurious route entries leak in.
	if len(defaultDS.Identity().RouteSet) != 0 {
		t.Fatalf("originating dialog RouteSet: got %v, want empty for direct UAC-UAS flow", defaultDS.Identity().RouteSet)
	}

	// The newly-active "consult" dialog must remain pristine — neither the
	// FSM event nor the dialog-metadata capture should have written to it.
	consultDS := uac.DialogManager().Get("consult")
	if consultDS == nil {
		t.Fatalf("consult dialog missing")
	}
	if got := consultDS.CurrentPhase(); got != dialog.PhaseInit {
		t.Fatalf("active-but-uninvolved dialog phase: got %q, want %q (event misrouted)",
			got, dialog.PhaseInit)
	}
	if consultDS.Identity().Established {
		t.Fatalf("active-but-uninvolved dialog Established: got true, want false (captureDialogState misrouted)")
	}
	if consultDS.Identity().RemoteTag != "" {
		t.Fatalf("active-but-uninvolved dialog RemoteTag: got %q, want empty (captureDialogState misrouted)", consultDS.Identity().RemoteTag)
	}
	if consultDS.Identity().RemoteURI != "" {
		t.Fatalf("active-but-uninvolved dialog RemoteURI: got %q, want empty (captureDialogState misrouted)", consultDS.Identity().RemoteURI)
	}
	if consultDS.Identity().LocalTag != "" {
		t.Fatalf("active-but-uninvolved dialog LocalTag: got %q, want empty (captureDialogState misrouted)", consultDS.Identity().LocalTag)
	}
	if len(consultDS.Identity().RouteSet) != 0 {
		t.Fatalf("active-but-uninvolved dialog RouteSet: got %v, want empty (captureDialogState misrouted)", consultDS.Identity().RouteSet)
	}
}

// TestDiagoTLSEndpointAcceptsInbound pins the Round 6 contract: every
// TLS-configured Diago endpoint listens with a server cert regardless of
// the name heuristic (which was removed). A peer can establish a fresh
// inbound TLS connection to a "UAC"-named endpoint's bind port and the
// handshake succeeds. Before Round 6, the listener was suppressed for
// UAC-named endpoints and this dial would have been refused.
func TestDiagoTLSEndpointAcceptsInbound(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	addr := freeTCPPort(t)

	// "UAC"-named endpoint over TLS — pre-Round-6, this would NOT bind a
	// TLS listener. Post-Round-6, the listener is always bound.
	d := NewDiago("UAC")
	if err := d.Start(ctx, types.Participant{
		Name: "UAC", Bind: addr, Transport: "tls",
	}); err != nil {
		t.Fatalf("Start UAC over TLS: %v", err)
	}
	defer func() { _ = d.Stop() }()

	conn, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("inbound TLS dial to UAC endpoint failed (listener not bound?): %v", err)
	}
	defer func() { _ = conn.Close() }()

	if err := conn.Handshake(); err != nil {
		t.Fatalf("inbound TLS handshake to UAC endpoint failed: %v", err)
	}

	awaitAcceptedTLS(t, ctx, d, conn.LocalAddr().String())
}

// TestDiagoSentDestAfterHostOverride: the sent destination is the address
// on the wire, not the hostname a host override replaces.
func TestDiagoSentDestAfterHostOverride(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	uasAddr := freeUDPPort(t)
	uas := NewDiago("UAS")
	if err := uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	_, port, _ := net.SplitHostPort(uasAddr)
	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return net.JoinHostPort("uas.invalid", port) })
	uac.SetHostOverrides(map[string]string{"uas.invalid": "127.0.0.1"})
	if err := uac.Start(ctx, types.Participant{Name: "UAC", Bind: freeUDPPort(t), Transport: "udp"}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "OPTIONS", Type: types.StepTypeSend}); err != nil {
		t.Fatalf("send: %v", err)
	}
	uac.currentCall.mu.Lock()
	defer uac.currentCall.mu.Unlock()
	if got := uac.currentCall.lastSentDest; got != net.JoinHostPort("127.0.0.1", port) {
		t.Errorf("lastSentDest = %q, want the overridden address", got)
	}
}

// TestDiagoTLSDialSupersedesAccepted: a handshake accepted from an address
// stops answering for it once the endpoint dials that address afresh.
func TestDiagoTLSDialSupersedesAccepted(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	d := NewDiago("UAC")
	if err := d.Start(ctx, types.Participant{Name: "UAC", Bind: freeTCPPort(t), Transport: "tls", TLSInsecure: true}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = d.Stop() }()

	cert, err := generateSelfSignedCert("peer.test")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", freeTCPPort(t), &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		if c, err := ln.Accept(); err == nil {
			_ = c.(*tls.Conn).Handshake()
		}
	}()

	peer := ln.Addr().String()
	d.mu.Lock()
	d.acceptedTLS = map[string]*tls.ConnectionState{peer: {ServerName: "stale.test"}}
	d.mu.Unlock()

	host, port, _ := net.SplitHostPort(peer)
	p, _ := strconv.Atoi(port)
	req := sip.NewRequest(sip.OPTIONS, sip.Uri{User: "x", Host: host, Port: p})
	req.SetTransport("TLS")
	if err := d.client.WriteRequest(req); err != nil {
		t.Fatalf("dial: %v", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if st := d.acceptedTLS[peer]; st != nil {
		t.Errorf("accepted handshake %q still answers for %s after a dial", st.ServerName, peer)
	}
}

// awaitAcceptedTLS waits for d to record the handshake it accepted from
// peer, under the address its messages carry as Source. TLS 1.3 completes
// the server side after the client's Handshake returns.
func awaitAcceptedTLS(t *testing.T, ctx context.Context, d *Diago, peer string) {
	t.Helper()
	recorded := func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.acceptedTLS[peer] != nil
	}
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for !recorded() {
		select {
		case <-ctx.Done():
			t.Fatalf("accepted handshake not recorded for %s", peer)
		case <-tick.C:
		}
	}
}

// TestDiagoNamedDialogCallIDAndCSeq pins the Fix #4 regression at the
// SIP-message boundary: a fresh INVITE sent on a named dialog (created
// via SetDialog) must carry a non-empty Call-ID and CSeq=1. Before
// dialog.NewState auto-initialized these fields, named dialogs went on
// the wire with Call-ID:"" and CSeq:0, which proxies reject.
func TestDiagoNamedDialogCallIDAndCSeq(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS", Bind: uasAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC", Bind: uacAddr, Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// Switch to a named dialog before any send — this exercises the gap
	// that existed before dialog.NewState auto-init.
	uac.SetDialog("call")

	if err := uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
	}); err != nil {
		t.Fatalf("UAC send INVITE on named dialog: %v", err)
	}

	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 3*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	// The UAS-received INVITE carries the wire-level Call-ID and CSeq.
	rxHeaders := uas.LastReceivedHeaders()
	if got := rxHeaders["Call-ID"]; got == "" {
		t.Fatalf("Call-ID on UAS-received INVITE must be non-empty; got empty (this is the Fix #4 regression)")
	}
	if got := rxHeaders["CSeq"]; got != "1 INVITE" {
		t.Fatalf("CSeq on UAS-received INVITE: got %q, want %q", got, "1 INVITE")
	}
}

// awaitRTPReady waits until RTP is armed on every endpoint, or fails.
func awaitRTPReady(t *testing.T, ds ...*Diago) {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, d := range ds {
			if !d.RTPReady() {
				return false
			}
		}
		return true
	}, 5*time.Second, 5*time.Millisecond, "RTP armed on every endpoint after the ACK")
}
