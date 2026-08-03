//go:build integration

package endpoint

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestConcurrentCalls_SharedEndpoints proves the concurrent-dialog refactor:
// N simultaneous calls run over ONE shared UAC endpoint and ONE shared UAS
// endpoint (fixed ports), with no "bind: address already in use" and no
// cross-talk — each call's Session sees only its own messages. This is the
// case the old per-call-endpoint benchmark could not do.
func TestConcurrentCalls_SharedEndpoints(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	// Shared UAS endpoint in server mode: each inbound INVITE server-creates a
	// Session and this autonomous responder answers it, then acknowledges BYE.
	uas := NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	uas.OnNewCall(func(s *Session) {
		if _, err := s.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 8*time.Second); err != nil {
			return
		}
		if err := s.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
			return
		}
		if _, err := s.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 8*time.Second); err != nil {
			return
		}
		_ = s.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
	})
	if err := uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	// Shared UAC endpoint.
	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp"}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	const N = 20
	errs := make([]error, N)
	var wg sync.WaitGroup
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := uac.OpenCall("default", false)
			defer func() { _ = s.Stop() }()

			if err := s.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}); err != nil {
				errs[i] = fmt.Errorf("send INVITE: %w", err)
				return
			}
			if _, err := s.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 10*time.Second); err != nil {
				errs[i] = fmt.Errorf("expect 200: %w", err)
				return
			}
			if err := s.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}); err != nil {
				errs[i] = fmt.Errorf("send ACK: %w", err)
				return
			}
			if err := s.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend}); err != nil {
				errs[i] = fmt.Errorf("send BYE: %w", err)
				return
			}
			if _, err := s.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 10*time.Second); err != nil {
				errs[i] = fmt.Errorf("expect 200-BYE: %w", err)
				return
			}
		}(i)
	}
	wg.Wait()

	for i, e := range errs {
		if e != nil {
			t.Errorf("call %d failed: %v", i, e)
		}
	}
}
