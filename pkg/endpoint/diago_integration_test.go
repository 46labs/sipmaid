//go:build integration

package endpoint

import (
	"context"
	"crypto/tls"
	"os"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/types"
)

func TestDiagoUACInviteUAS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Start UAS on 127.0.0.1:15062
	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return "127.0.0.1:15060"
		}
		return ""
	})
	err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      "127.0.0.1:15062",
		Transport: "udp",
	})
	if err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer uas.Stop()

	// 2. Start UAC on 127.0.0.1:15060
	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return "127.0.0.1:15062"
		}
		return ""
	})
	err = uac.Start(ctx, types.Participant{
		Name:      "UAC",
		Bind:      "127.0.0.1:15060",
		Transport: "udp",
	})
	if err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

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

	// Give a moment for the ACK to arrive.
	time.Sleep(100 * time.Millisecond)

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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Start UAS on 127.0.0.1:15092
	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return "127.0.0.1:15090"
		}
		return ""
	})
	err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      "127.0.0.1:15092",
		Transport: "udp",
	})
	if err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer uas.Stop()

	// Verify media session was created on start.
	if uas.mediaSess == nil {
		t.Fatal("UAS mediaSess is nil after Start")
	}
	t.Logf("UAS media session created, local RTP addr: %s", uas.mediaSess.Laddr.String())

	// 2. Start UAC on 127.0.0.1:15090
	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return "127.0.0.1:15092"
		}
		return ""
	})
	err = uac.Start(ctx, types.Participant{
		Name:      "UAC",
		Bind:      "127.0.0.1:15090",
		Transport: "udp",
	})
	if err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

	if uac.mediaSess == nil {
		t.Fatal("UAC mediaSess is nil after Start")
	}
	t.Logf("UAC media session created, local RTP addr: %s", uac.mediaSess.Laddr.String())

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
	if uas.mediaSess.Raddr.IP == nil {
		t.Fatal("UAS mediaSess.Raddr is nil after receiving INVITE with SDP")
	}
	t.Logf("UAS remote RTP addr from INVITE SDP: %s", uas.mediaSess.Raddr.String())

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
	if uac.mediaSess.Raddr.IP == nil {
		t.Fatal("UAC mediaSess.Raddr is nil after receiving 200 OK with SDP")
	}
	t.Logf("UAC remote RTP addr from 200 OK SDP: %s", uac.mediaSess.Raddr.String())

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

	// Give a moment for UAS to receive ACK and initialize RTP.
	time.Sleep(200 * time.Millisecond)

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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	recFile := "/tmp/sipmaid-test-rec.wav"

	// 1. Start UAS on 127.0.0.1:15096
	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return "127.0.0.1:15094"
		}
		return ""
	})
	err := uas.Start(ctx, types.Participant{
		Name:      "UAS",
		Bind:      "127.0.0.1:15096",
		Transport: "udp",
	})
	if err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer uas.Stop()

	// 2. Start UAC on 127.0.0.1:15094
	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return "127.0.0.1:15096"
		}
		return ""
	})
	err = uac.Start(ctx, types.Participant{
		Name:      "UAC",
		Bind:      "127.0.0.1:15094",
		Transport: "udp",
	})
	if err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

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

	// Wait for ACK to arrive and RTP to initialize on both sides.
	time.Sleep(200 * time.Millisecond)

	if !uac.RTPReady() {
		t.Fatal("UAC RTP not ready after ACK")
	}
	if !uas.RTPReady() {
		t.Fatal("UAS RTP not ready after ACK")
	}

	// 4. Start recording on UAS
	t.Log("UAS starting recording")
	err = uas.RecordAudio(ctx, recFile)
	if err != nil {
		t.Fatalf("UAS RecordAudio: %v", err)
	}

	// 5. Play audio from UAC
	t.Log("UAC playing reference.wav")
	err = uac.PlayAudio(ctx, "../../audio/reference.wav")
	if err != nil {
		t.Fatalf("UAC PlayAudio: %v", err)
	}

	// 6. Wait for last packets to arrive, then stop recording
	time.Sleep(200 * time.Millisecond)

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
	os.Remove(recFile)

	t.Log("Media playback and recording test completed successfully")
}

// TestDiagoTLSEndpointAcceptsInbound pins the Round 6 contract: every
// TLS-configured Diago endpoint listens with a server cert regardless of
// the name heuristic (which was removed). A peer can establish a fresh
// inbound TLS connection to a "UAC"-named endpoint's bind port and the
// handshake succeeds. Before Round 6, the listener was suppressed for
// UAC-named endpoints and this dial would have been refused.
func TestDiagoTLSEndpointAcceptsInbound(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// "UAC"-named endpoint over TLS — pre-Round-6, this would NOT bind a
	// TLS listener. Post-Round-6, the listener is always bound.
	d := NewDiago("UAC")
	if err := d.Start(ctx, types.Participant{
		Name: "UAC", Bind: "127.0.0.1:15071", Transport: "tls",
	}); err != nil {
		t.Fatalf("Start UAC over TLS: %v", err)
	}
	defer d.Stop()

	// Brief settle: ListenAndServeTLS runs in a goroutine; the Start path
	// waits on listenReady before returning for the TLS case, so dialing
	// immediately should succeed. Add a tiny retry only if needed.
	conn, err := tls.Dial("tcp", "127.0.0.1:15071", &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("inbound TLS dial to UAC endpoint failed (listener not bound?): %v", err)
	}
	defer func() { _ = conn.Close() }()

	if err := conn.Handshake(); err != nil {
		t.Fatalf("inbound TLS handshake to UAC endpoint failed: %v", err)
	}

	// Confirm the inbound capture fired — proves both that the listener
	// accepted AND that the VerifyConnection wiring writes to the receive
	// side (Round 5 contract still holds).
	if d.LastReceivedTransport().TLS == nil {
		t.Fatalf("expected lastReceivedTLSState populated after inbound handshake, got nil")
	}
}

// TestDiagoNamedDialogCallIDAndCSeq pins the Fix #4 regression at the
// SIP-message boundary: a fresh INVITE sent on a named dialog (created
// via SetDialog) must carry a non-empty Call-ID and CSeq=1. Before
// dialog.NewState auto-initialized these fields, named dialogs went on
// the wire with Call-ID:"" and CSeq:0, which proxies reject.
func TestDiagoNamedDialogCallIDAndCSeq(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return "127.0.0.1:15060"
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS", Bind: "127.0.0.1:15062", Transport: "udp",
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer uas.Stop()

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return "127.0.0.1:15062"
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC", Bind: "127.0.0.1:15060", Transport: "udp",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer uac.Stop()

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
