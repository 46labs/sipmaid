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
// the frame the hold would have sent next, unless another send went first. A
// BYE or CANCEL on the call or a failed initial INVITE (endCallHolds), the
// call's teardown (closeHolds), a new writer (a re-INVITE that moved the
// stream) or a failed write end it too, and the play after starts a
// talkspurt. After a BYE, CANCEL or failed INVITE no hold starts until the
// next initial INVITE (reopenHolds); after teardown, none.

// heldStream is a running hold.
type heldStream struct {
	cancel context.CancelFunc
	done   chan struct{}
	// writer is the writer the send before the hold played on; the hold
	// sends on it only. start is when its first frame is due.
	writer *media.RTPPacketWriter
	start  time.Time
	// running reports a hold that took the send slot to send. Guarded by
	// holdMu.
	running bool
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
// ended since, or holds are off (endCallHolds, closeHolds), no hold starts. A
// hold it replaces is cancelled and stops on its own: only the call's latest
// hold is ended and waited for.
func (c *call) startHold(gen uint64, file string, writer *media.RTPPacketWriter, start time.Time, skew int, marker bool) {
	ctx, cancel := context.WithCancel(context.Background())
	h := &heldStream{cancel: cancel, done: make(chan struct{}), writer: writer, start: start, end: start, resumable: !marker}
	c.holdMu.Lock()
	if c.holdGen != gen || c.holdsEnded || c.holdsClosed {
		c.holdMu.Unlock()
		cancel()
		return
	}
	if old := c.hold; old != nil {
		old.cancel()
	}
	c.hold = h
	c.holdMu.Unlock()
	shape := sendShape{skew: skew, resume: !marker, oneStream: true}
	go func() {
		defer close(h.done)
		// Until a frame before its first is due, the hold leaves the slot
		// free: comfort noise fills the rest of a gap the window closed in.
		timer := time.NewTimer(time.Until(start.Add(-shape.frame())))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		c.sendMu.Lock()
		defer c.sendMu.Unlock()
		// A send waiting for the slot goes first, from where this hold
		// would have started.
		c.holdMu.Lock()
		h.running = c.sendsWaiting == 0 && ctx.Err() == nil
		c.holdMu.Unlock()
		if !h.running {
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
// ended, if the send can go on from it. The caller unlocks sendMu. A send
// waiting for the slot keeps a hold started meanwhile from sending
// (sendsWaiting), so it never waits behind one.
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
	// Another send took the slot after the hold ended: the stream goes on
	// from that send, not the hold. A hold's end is the sentAt it, or the
	// send before it, left.
	if held != nil && !held.end.Equal(c.sentAt) {
		held = nil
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

// endHold ends the call's hold, if any, and returns it once it has stopped.
// The caller holds neither sendMu nor mu.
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

// endCallHolds ends the call's hold and starts none, from a playback under
// way or a later one, until the next initial INVITE (reopenHolds): the call,
// or its early dialog, ended. It waits only for a hold that is sending,
// which stops at its next frame, so a SIP handler does not wait on a hold
// still queued for the slot.
func (c *call) endCallHolds() {
	c.holdMu.Lock()
	c.holdGen++
	c.holdsEnded = true
	h := c.hold
	c.hold = nil
	var running bool
	if h != nil {
		h.cancel()
		running = h.running
	}
	c.holdMu.Unlock()
	if running {
		<-h.done
	}
}

// closeHolds is endCallHolds for the call's teardown: no hold starts after it.
func (c *call) closeHolds() {
	c.holdMu.Lock()
	c.holdsClosed = true
	c.holdMu.Unlock()
	c.endCallHolds()
}

// reopenHolds lets holds start again after endCallHolds: a new initial
// INVITE was sent or received.
func (c *call) reopenHolds() {
	c.holdMu.Lock()
	c.holdsEnded = false
	c.holdMu.Unlock()
}

// holding reports a hold that is sending, or whose first frame is due within
// a frame.
func (c *call) holding() bool {
	c.holdMu.Lock()
	h := c.hold
	c.holdMu.Unlock()
	if h == nil || time.Now().Before(h.start.Add(-sendWait)) {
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
