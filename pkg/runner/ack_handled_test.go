package runner

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
)

// ackEvents records, in order, a sender's sends and a receiver's NextAck
// snapshot and wait.
type ackEvents struct {
	mu  sync.Mutex
	log []string
}

func (e *ackEvents) add(s string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.log = append(e.log, s)
}

func (e *ackEvents) String() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return strings.Join(e.log, ",")
}

// ackSender sends a fixed body.
type ackSender struct {
	*endpoint.Mock
	ev   *ackEvents
	body string
}

func (s ackSender) Send(ctx context.Context, step types.Step) error {
	s.ev.add("send")
	s.SetLastSent(map[string]string{"Content-Type": "application/sdp"}, []byte(s.body))
	return s.Mock.Send(ctx, step)
}

// ackReceiver records NextAck's snapshot and wait.
type ackReceiver struct {
	*endpoint.Mock
	ev *ackEvents
}

func (r ackReceiver) NextAck() func(context.Context) error {
	r.ev.add("snapshot")
	return func(context.Context) error {
		r.ev.add("wait")
		return nil
	}
}

// TestExecuteSend_AckWaitsForReceiver: an ACK between two controlled
// endpoints that carries SDP ends its step only once the receiver has
// handled it, the snapshot taken before it leaves; a bodyless ACK, or a
// request other than ACK, does not wait.
func TestExecuteSend_AckWaitsForReceiver(t *testing.T) {
	t.Parallel()
	const offer = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 8\r\n"
	for _, tc := range []struct {
		name, method, body, want string
	}{
		{"ACK with SDP", "ACK", offer, "snapshot,send,wait"},
		{"bodyless ACK", "ACK", "", "snapshot,send"},
		{"BYE", "BYE", offer, "send"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ev := &ackEvents{}
			r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{
				"UAC": ackSender{endpoint.NewMock("UAC"), ev, tc.body},
				"UAS": ackReceiver{endpoint.NewMock("UAS"), ev},
			}, nil)
			step := types.Step{Type: types.StepTypeSend, From: "UAC", To: "UAS", Method: tc.method}
			if res := r.executeSend(context.Background(), step, time.Now()); !res.Passed {
				t.Fatalf("step failed: %s", res.Error)
			}
			if got := ev.String(); got != tc.want {
				t.Errorf("events = %q, want %q", got, tc.want)
			}
		})
	}
}
