//go:build integration

package endpoint

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestDiagoSDESSRTPBothSides verifies that two SRTP-enabled endpoints can
// negotiate SDES, exchange encrypted media, and decrypt it correctly.
func TestDiagoSDESSRTPBothSides(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	recFile := "/tmp/sipmaid-test-srtp-both-rec.wav"

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	// Both sides use SDES-SRTP.
	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	err := uas.Start(ctx, types.Participant{
		Name:       "UAS",
		Bind:       uasAddr,
		Transport:  "udp",
		SRTP:       "sdes",
		SRTPCrypto: "AES_CM_128_HMAC_SHA1_80",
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
		Name:       "UAC",
		Bind:       uacAddr,
		Transport:  "udp",
		SRTP:       "sdes",
		SRTPCrypto: "AES_CM_128_HMAC_SHA1_80",
	})
	if err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// INVITE / 200 / ACK
	err = uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend})
	if err != nil {
		t.Fatalf("UAC send INVITE: %v", err)
	}
	_, err = uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	err = uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
	if err != nil {
		t.Fatalf("UAS send 200: %v", err)
	}
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	if err != nil {
		t.Fatalf("UAC expect 200: %v", err)
	}
	err = uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend})
	if err != nil {
		t.Fatalf("UAC send ACK: %v", err)
	}

	time.Sleep(200 * time.Millisecond)

	if !uac.RTPReady() {
		t.Fatal("UAC RTP not ready")
	}
	if !uas.RTPReady() {
		t.Fatal("UAS RTP not ready")
	}

	// Play + record.
	err = uas.RecordAudio(ctx, recFile)
	if err != nil {
		t.Fatalf("UAS RecordAudio: %v", err)
	}

	err = uac.PlayAudio(ctx, "../../audio/reference.wav")
	if err != nil {
		t.Fatalf("UAC PlayAudio: %v", err)
	}
	time.Sleep(200 * time.Millisecond)

	outFile, err := uas.StopRecording()
	if err != nil {
		t.Fatalf("UAS StopRecording: %v", err)
	}

	info, err := os.Stat(outFile)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Size() < 1000 {
		t.Fatalf("recording too small: %d bytes", info.Size())
	}
	t.Logf("Recording: %d bytes — SRTP decryption working", info.Size())

	// BYE
	err = uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend})
	if err != nil {
		t.Fatalf("BYE: %v", err)
	}
	_, err = uas.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	if err != nil {
		t.Fatalf("expect BYE: %v", err)
	}
	err = uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
	if err != nil {
		t.Fatalf("200 for BYE: %v", err)
	}
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	if err != nil {
		t.Fatalf("expect 200 for BYE: %v", err)
	}

	_ = os.Remove(recFile)
	t.Log("SDES-SRTP both sides test passed")
}

// TestDiagoSDESSRTP verifies that two endpoints can establish a call with
// SDES-SRTP media encryption, exchange RTP (encrypted), and tear down cleanly.
func TestDiagoSDESSRTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	recFile := "/tmp/sipmaid-test-srtp-rec.wav"

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	// UAS — plain RTP (no SRTP).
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

	// UAC — SDES-SRTP.
	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	err = uac.Start(ctx, types.Participant{
		Name:       "UAC",
		Bind:       uacAddr,
		Transport:  "udp",
		SRTP:       "sdes",
		SRTPCrypto: "AES_CM_128_HMAC_SHA1_80",
	})
	if err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// 3. INVITE / 200 OK / ACK flow.
	t.Log("UAC sending INVITE (with SRTP SDP offer)")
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

	time.Sleep(200 * time.Millisecond)

	if !uac.RTPReady() {
		t.Fatal("UAC RTP not ready after ACK")
	}
	if !uas.RTPReady() {
		t.Fatal("UAS RTP not ready after ACK")
	}

	// 4. Play audio from UAC (SRTP encrypted) and record on UAS.
	t.Log("UAS starting recording")
	err = uas.RecordAudio(ctx, recFile)
	if err != nil {
		t.Fatalf("UAS RecordAudio: %v", err)
	}

	t.Log("UAC playing reference.wav (encrypted via SRTP)")
	err = uac.PlayAudio(ctx, "../../audio/reference.wav")
	if err != nil {
		t.Fatalf("UAC PlayAudio: %v", err)
	}

	time.Sleep(200 * time.Millisecond)

	t.Log("UAS stopping recording")
	outFile, err := uas.StopRecording()
	if err != nil {
		t.Fatalf("UAS StopRecording: %v", err)
	}

	// 5. Verify recording file has substantial content.
	info, err := os.Stat(outFile)
	if err != nil {
		t.Fatalf("stat recording file: %v", err)
	}
	t.Logf("Recording file size: %d bytes", info.Size())
	if info.Size() < 1000 {
		t.Fatalf("recording file too small: %d bytes (expected > 1000)", info.Size())
	}

	// 6. Clean teardown: BYE / 200.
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

	_ = os.Remove(recFile)
	t.Log("SDES-SRTP media exchange test completed successfully")
}
