//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/sipmaid/sipmaid/pkg/types"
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
