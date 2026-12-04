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
// the call ends it before it starts (acquireSend); a play then goes on from
// the frame the hold would have sent next. A BYE or CANCEL on the call, a
// failed initial INVITE, the call's teardown (endCallHolds), a new writer (a
// re-INVITE that moved the stream) or a failed write end it too, and the play
// after starts a talkspurt.

// heldStream is a running hold.
type heldStream struct {
	cancel context.CancelFunc
	done   chan struct{}
	// writer is the writer the send before the hold played on; the hold
	// sends on it only.
	writer *media.RTPPacketWriter
	// end is when the frame the hold would have sent next was due; resumable
	// reports a hold a send can go on from: one that send ended with its
	// stream unbroken. Set when the hold starts, as a hold that never sent
	// leaves them, and by the hold under sendMu once it sent.
	end       time.Time
	resumable bool
}

// errNewStream ends a hold whose writer changed.
var errNewStream = errors.New("the call's stream moved to a new writer")

// startHold starts a hold that sends file on writer, the writer the send
// before it played on, its first frame due at start; with marker that frame
// starts a talkspurt, else it goes on from the send's stream. gen is holdGen
// when the playback started (holdGeneration): if the call or its early dialog
// ended since, no hold starts. A hold it replaces is cancelled, and stops on
// its own: only the call's latest hold is ended and waited for.
func (c *call) startHold(gen uint64, file string, writer *media.RTPPacketWriter, start time.Time, skew int, marker bool) {
	ctx, cancel := context.WithCancel(context.Background())
	h := &heldStream{cancel: cancel, done: make(chan struct{}), writer: writer, end: start, resumable: !marker}
	c.holdMu.Lock()
	if c.holdGen != gen {
		c.holdMu.Unlock()
		cancel()
		return
	}
	if old := c.hold; old != nil {
		old.cancel()
	}
	c.hold = h
	c.holdMu.Unlock()
	go func() {
		defer close(h.done)
		c.sendMu.Lock()
		defer c.sendMu.Unlock()
		// A send waiting for the slot goes first, from where this hold
		// would have started.
		c.holdMu.Lock()
		waiting := c.sendsWaiting > 0
		c.holdMu.Unlock()
		if waiting || ctx.Err() != nil {
			return
		}
		// The first frame goes out on writer only: on a stream a re-INVITE
		// moved since, the hold ends (errNewStream) without sending.
		first := true
		current := func() (*media.RTPPacketWriter, uint8) {
			w, pt := c.currentWriter()
			if first {
				first = false
				return writer, pt
			}
			return w, pt
		}
		shape := sendShape{skew: skew, resume: !marker, oneStream: true}
		at := start.Add(-shape.frame())
		if marker {
			// A talkspurt after a pause: the clock runs through the pause,
			// as for a send.
			at = c.sendStart(at)
			c.resumeClock(writer, int(media.CodecAudioFromSession(c.media.load().sess).SampleRate), at)
		}
		next, sentOn, err := playWAVEncoded(ctx, at, file, math.MaxInt32, shape, current, c.wavEncoder)
		// One that sent nothing leaves a talkspurt to start.
		h.end, h.resumable = next, errors.Is(err, context.Canceled) && (!marker || sentOn != nil)
		c.sentAt = next
	}()
}

// acquireSend takes the call's send slot (sendMu) and returns the hold it
// ended, if any. The caller unlocks sendMu. A send waiting for
// the slot keeps a hold started meanwhile from sending (sendsWaiting), so it
// never waits behind one.
func (c *call) acquireSend() *heldStream {
	c.holdMu.Lock()
	c.sendsWaiting++
	c.holdMu.Unlock()
	held := c.endHold()
	c.sendMu.Lock()
	c.holdMu.Lock()
	defer c.holdMu.Unlock()
	c.sendsWaiting--
	if h := c.hold; h != nil {
		// Started while this send waited, so it sent nothing.
		c.hold = nil
		h.cancel()
		held = h
	}
	return held
}

// holdGeneration is holdGen now, for a playback starting: a hold after it
// starts only if the call and its early dialog last that long.
func (c *call) holdGeneration() uint64 {
	c.holdMu.Lock()
	defer c.holdMu.Unlock()
	return c.holdGen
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

// endCallHolds ends the call's hold and keeps a send already under way from
// starting one: the call, or its early dialog, ended. The caller holds
// neither sendMu nor mu.
func (c *call) endCallHolds() {
	c.holdMu.Lock()
	c.holdGen++
	c.holdMu.Unlock()
	c.endHold()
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
