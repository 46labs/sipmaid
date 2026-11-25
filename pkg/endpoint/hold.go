package endpoint

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/emiago/diago/media"
)

// A hold keeps a call's stream going between two plays (audio.Playback.Hold),
// as a carrier's announcement runs on through the signaling: the last play's
// file again from its start, looping, each frame due 20 ms after the one
// before, the RTP clock and sequence running on, no marker. The next send on
// the call ends it before it starts; a play then goes on from the frame the
// hold would have sent next. A BYE or CANCEL on the
// call, the call's teardown, a new writer (a re-INVITE that moved the stream)
// or a failed write end it too, and the play after starts a talkspurt.

// heldStream is a running hold.
type heldStream struct {
	cancel context.CancelFunc
	done   chan struct{}
	writer *media.RTPPacketWriter
	// end is when the frame the hold would have sent next was due; resumable
	// reports a hold ended by endHold on writer. Both are set before done
	// closes.
	end       time.Time
	resumable bool
}

// errNewStream ends a hold whose writer changed.
var errNewStream = errors.New("the call's stream moved to a new writer")

// startHold starts a hold on writer that sends file from end, when the send
// before it was due to end. The caller holds sendMu: the hold takes it once
// that send returns, and CN sees the hold in between (holding).
func (c *call) startHold(file string, writer *media.RTPPacketWriter, end time.Time, skew int) {
	ctx, cancel := context.WithCancel(context.Background())
	h := &heldStream{cancel: cancel, done: make(chan struct{}), writer: writer}
	c.holdMu.Lock()
	c.hold = h
	c.holdMu.Unlock()
	go func() {
		defer close(h.done)
		c.sendMu.Lock()
		defer c.sendMu.Unlock()
		shape := sendShape{skew: skew, resume: true, oneStream: true}
		next, err := playWAVEncoded(ctx, end.Add(-shape.frame()), file, math.MaxInt32, shape, c.currentWriter, c.wavEncoder)
		h.end, h.resumable = next, errors.Is(err, context.Canceled)
		c.sentAt = next
	}()
}

// endHold ends the call's hold, if any, and returns it once it has stopped
// sending. The caller holds neither sendMu nor mu.
func (c *call) endHold() *heldStream {
	c.holdMu.Lock()
	h := c.hold
	c.hold = nil
	c.holdMu.Unlock()
	if h != nil {
		h.cancel()
		<-h.done
	}
	return h
}

// holding reports a hold that is still sending.
func (c *call) holding() bool {
	c.holdMu.Lock()
	h := c.hold
	c.holdMu.Unlock()
	if h == nil {
		return false
	}
	select {
	case <-h.done:
		return false
	default:
		return true
	}
}

// currentWriter is the call's writer and audio payload type now.
func (c *call) currentWriter() (*media.RTPPacketWriter, uint8) {
	v := c.media.load()
	return v.writer, media.CodecAudioFromSession(v.sess).PayloadType
}
