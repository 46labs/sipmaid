//go:build integration

package endpoint

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/types"
)

// headerTap is a Collector that also keeps each received RTP header.
type headerTap struct {
	*mediapkg.Collector
	mu   sync.Mutex
	hdrs []rtp.Header
}

func (h *headerTap) OnRTPRead(pkt *rtp.Packet, at time.Time) {
	h.mu.Lock()
	h.hdrs = append(h.hdrs, pkt.Header)
	h.mu.Unlock()
	h.Collector.OnRTPRead(pkt, at)
}

func (h *headerTap) headers() []rtp.Header {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.hdrs)
}

// stalledPair is a CN-capable pair that shares one SendLedger and tracks
// RTP, as a run that asserts rtp_max_gap builds it.
func stalledPair(t *testing.T, ctx context.Context) *pair {
	ledger := NewSendLedger()
	return newPair(t, ctx,
		beforeStart(func(d *Diago) { d.SetSendLedger(ledger); d.TrackRTP(true) }),
		withUAC(types.Participant{SendCN: true, CN: true}), withUAS(types.Participant{CN: true}), rtpArmed())
}

// TestCNStallIsNotAGap: a CN sender stalled for 300 ms sends the packets
// due in the stall late, not never, and the UAS times them on schedule: no
// gap. A send holding the lock for as long owes no CN for its time.
func TestCNStallIsNotAGap(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, tc := range []struct {
		name    string
		sending bool
	}{{"stall", false}, {"send", true}} {
		t.Run(tc.name, func(t *testing.T) {
			p := stalledPair(t, ctx)
			c := p.UAC.currentCall
			// The stall falls between packets of the window: a first packet's
			// wait does not count.
			got := &headerTap{Collector: mediapkg.New("UAS")}
			got.Start()
			t.Cleanup(got.Stop)
			p.UAS.SetRTPObserver(got)
			p.UAS.MarkGap()
			require.Eventually(t, func() bool { return got.Stats().PacketsRecv >= 2 }, 2*time.Second, 5*time.Millisecond)

			c.sendMu.Lock()
			before := got.Stats().PacketsRecv
			time.Sleep(300 * time.Millisecond) // the stall
			if tc.sending {
				c.sentAt = time.Now() // as a send that held it would
			}
			c.sendMu.Unlock()
			// The stall's three late packets and one on time, or after a send
			// two on time.
			after := 4
			if tc.sending {
				after = 2
			}
			require.Eventually(t, func() bool { return got.Stats().PacketsRecv >= before+after }, 2*time.Second, 5*time.Millisecond)

			g, tracked := p.UAS.TakeGap(time.Now())
			require.True(t, tracked)
			if tc.sending {
				assert.GreaterOrEqual(t, g.Max, 300*time.Millisecond, "CN resumes after the send, owing none for its time: %s", g.Where)
				var cn []uint16
				for _, h := range got.headers() {
					if h.PayloadType == cnPayloadType {
						cn = append(cn, h.SequenceNumber)
					}
				}
				for i := 1; i < len(cn); i++ {
					assert.Equal(t, cn[i-1]+1, cn[i], "the CN skipped for the send took no sequence number")
				}
				return
			}
			assert.GreaterOrEqual(t, g.Packets, 5, "the CN due in the stall went out")
			assert.Less(t, g.Max, 200*time.Millisecond, "the stall is the sender's, not a gap: %s", g.Where)
		})
	}
}
