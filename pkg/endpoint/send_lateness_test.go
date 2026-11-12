package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
)

// declaredDue is the due time the sender declared for ssrc's frame, read from
// inside its write as the ledger does: zero outside a scheduled write.
func declaredDue(ssrc uint32) time.Time {
	declared.Lock()
	defer declared.Unlock()
	return declared.due[ssrc]
}

// sendCeiling bounds how late a scheduled frame may go out. It leaves room
// for a process stall under -race on a loaded machine, and a pacer that
// drifts a few ms a frame still crosses it within one 1.5 s play.
const sendCeiling = 250 * time.Millisecond

// assertSentOnTime: every packet went out no earlier than it was due and
// within sendCeiling after.
func assertSentOnTime(t *testing.T, at, due []time.Time) {
	t.Helper()
	require.Len(t, due, len(at))
	for i := range at {
		late := at[i].Sub(due[i])
		assert.GreaterOrEqual(t, late, time.Duration(0), "packet %d goes out no earlier than due", i)
		assert.Less(t, late, sendCeiling, "packet %d goes out within %v of due", i, sendCeiling)
	}
}

func TestSendLedger(t *testing.T) {
	t.Parallel()

	s := NewSendLedger()
	t0 := time.Now()
	h := func(ssrc uint32, seq uint16) rtp.Header {
		return rtp.Header{SSRC: ssrc, SequenceNumber: seq, Timestamp: uint32(seq) * 160}
	}

	s.wrote(h(1, 1), t0)
	assert.Zero(t, s.lateness(h(1, 1)), "a write no sender declared is not recorded")

	done := declare(1, t0)
	s.wrote(h(1, 2), t0.Add(250*time.Millisecond))
	done()
	assert.Equal(t, 250*time.Millisecond, s.lateness(h(1, 2)))
	assert.Equal(t, 250*time.Millisecond, s.lateness(h(9, 2)), "a relay that rewrote the SSRC")
	s.wrote(h(1, 3), t0.Add(time.Second))
	assert.Zero(t, s.lateness(h(1, 3)), "done ends the declaration")
	assert.Zero(t, NewSendLedger().lateness(h(1, 2)), "another run's ledger knows nothing of it")
	assert.Zero(t, (*SendLedger)(nil).lateness(h(1, 2)), "no ledger, no correction")

	done = declare(2, t0)
	s.wrote(h(2, 2), t0.Add(40*time.Millisecond))
	done()
	assert.Equal(t, 40*time.Millisecond, s.lateness(h(2, 2)), "each SSRC its own")
	assert.Zero(t, s.lateness(h(9, 2)), "two sources sent that frame: no guess")

	done = declare(3, t0.Add(time.Second))
	s.wrote(h(3, 4), t0)
	done()
	assert.Zero(t, s.lateness(h(3, 4)), "early is not late")

	old := NewSendLedger()
	done = declare(5, t0.Add(-2*sentTTL))
	old.wrote(h(5, 6), t0.Add(-sentTTL-time.Second))
	done()
	assert.Zero(t, old.lateness(h(5, 6)), "a record past sentTTL is not read, write or no write since")

	done = declare(4, t0)
	s.wrote(h(4, 5), t0.Add(2*sentTTL))
	done()
	_, kept := s.late[sentKey{2, 320, 0}]
	assert.False(t, kept, "a write prunes records past sentTTL")
}

// loopbackCapture stands in for the transport and a receiver in the same
// process: it stamps each write as rtpTransport.WriteRTP does, then delivers
// it at once to a Continuity, with and without the sender's lateness.
type loopbackCapture struct {
	stallAt, n int
	stall      time.Duration
	ledger     *SendLedger
	known, raw mediapkg.Continuity
}

func (l *loopbackCapture) WriteRTP(p *rtp.Packet) error {
	if l.n == l.stallAt {
		time.Sleep(l.stall)
	}
	l.n++
	now := time.Now()
	l.ledger.wrote(p.Header, now)
	l.known.Packet(p.Header, now, l.ledger.lateness(p.Header))
	l.raw.Packet(p.Header, now, 0)
	return nil
}

// TestPlayWAVStallIsNotTransit: a sender stalled for 250 ms mid-play writes
// the frames due in it late; a receiver in the same process times them as
// on schedule (rtp_continuous, rtp_max_gap), which without the lateness read
// as 250 ms of transit.
func TestPlayWAVStallIsNotTransit(t *testing.T) {
	t.Parallel()
	sink := &loopbackCapture{stallAt: 10, stall: 250 * time.Millisecond, ledger: NewSendLedger()}
	sink.known.MarkGap()
	sink.raw.MarkGap()
	w := media.NewRTPPacketWriter(sink, media.CodecAudioUlaw)
	end, err := playWAVFollowing(context.Background(), time.Now(), "../../audio/tone-440.wav", 1, sendShape{}, func() (*media.RTPPacketWriter, uint8) {
		return w, media.CodecAudioUlaw.PayloadType
	})
	require.NoError(t, err)

	raw := sink.raw.Take()
	require.Greater(t, raw.Transit, 200*time.Millisecond, "the stall reproduces")
	known := sink.known.Take()
	assert.Less(t, known.Transit, 100*time.Millisecond, "the sender's stall is not the path's: %s", known.Worst)
	gap := sink.known.TakeGap(end)
	assert.Less(t, gap.Max, 100*time.Millisecond, "nor a gap: %s", gap.Where)
}
