package endpoint

import (
	"context"
	"fmt"
	"hash/maphash"
	"slices"
	"strings"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/46labs/sipmaid/pkg/types"
)

// sentMsg is a message a step put on the wire, as a @retransmit copy
// repeats it: the step's Index (-1 until its Send returns), and when it or
// its last copy went out.
type sentMsg struct {
	msg  sip.Message
	step int
	at   time.Time
}

// repeatMsg is an inbound retransmission, its wireHash, and whether a step
// took it.
type repeatMsg struct {
	msg     sip.Message
	hash    uint64
	claimed bool
}

// recordSent keeps msg as an original a copy may repeat. c.mu held.
func (c *call) recordSent(msg sip.Message) {
	c.sent = append(c.sent, &sentMsg{msg: msg, step: -1})
}

// wroteAt marks the message last recorded as on the wire since at, before
// its step: sipgo's ACK to a non-2xx.
func (c *call) wroteAt(at time.Time) {
	c.mu.Lock()
	c.sent[len(c.sent)-1].at = at
	c.mu.Unlock()
}

// sentBy runs send, the Send of a step that is not a copy, and stamps what
// it put on the wire with the step's Index and, unless it went out earlier
// (wroteAt), the time it returned: the original is on the wire then,
// however long routing took.
func (c *call) sentBy(step types.Step, send func() error) error {
	c.mu.Lock()
	n := len(c.sent)
	c.mu.Unlock()
	if err := send(); err != nil {
		return err
	}
	now := time.Now()
	c.mu.Lock()
	for _, s := range c.sent[n:] {
		s.step = step.Index
		if s.at.IsZero() {
			s.at = now
		}
	}
	c.mu.Unlock()
	return nil
}

// noteReceived keeps the wireHash of msg, what step matched, for the step's
// copies to match, while copies are counted.
func (d *Diago) noteReceived(c *call, step types.Step, msg incomingMsg) {
	if !d.countCopies.Load() {
		return
	}
	var h uint64
	switch {
	case msg.request != nil:
		h = d.wireHash(msg.request)
	case msg.response != nil:
		h = d.wireHash(msg.response)
	default:
		return
	}
	c.mu.Lock()
	if c.received == nil {
		c.received = make(map[int]uint64)
	}
	c.received[step.Index] = h
	c.mu.Unlock()
}

// sentOriginal is the message step, a copy, repeats: the last one its
// original step sent of the copy's kind. c.mu held.
func (c *call) sentOriginal(step types.Step) *sentMsg {
	for _, s := range slices.Backward(c.sent) {
		if s.step == step.RetransmitOf && copyOf(s.msg, step) {
			return s
		}
	}
	return nil
}

// repeatOf reports whether r repeats what step's original took, or, with
// nothing kept for it, a message of its kind. c.mu held.
func (c *call) repeatOf(r *repeatMsg, step types.Step) bool {
	if !copyOf(r.msg, step) {
		return false
	}
	h, ok := c.received[step.RetransmitOf]
	return !ok || r.hash == h
}

// copyOf reports whether msg is of the kind step, a copy, repeats.
func copyOf(msg sip.Message, step types.Step) bool {
	switch m := msg.(type) {
	case *sip.Request:
		return step.Type == types.StepTypeSend && strings.EqualFold(string(m.Method), step.Method)
	case *sip.Response:
		return step.Type == types.StepTypeResponse && m.StatusCode == step.StatusCode &&
			(step.ExpectedCSeqMethod == "" || strings.EqualFold(cseqMethodFromResponse(m), step.ExpectedCSeqMethod))
	}
	return false
}

// resendOn writes step's original again, byte for byte, straight to the
// transport: outside any transaction, so no state changes. It goes out the
// step's delay after the original or its last copy did.
func (d *Diago) resendOn(ctx context.Context, c *call, step types.Step) error {
	delay, err := step.RetransmitDelay()
	if err != nil {
		return err
	}
	c.mu.Lock()
	orig := c.sentOriginal(step)
	var due time.Time
	if orig != nil {
		due = orig.at.Add(delay)
	}
	c.mu.Unlock()
	if orig == nil {
		if step.Type == types.StepTypeResponse && strings.EqualFold(step.ExpectedCSeqMethod, string(sip.CANCEL)) {
			return fmt.Errorf("diago %q: @retransmit: the transaction layer sent the 200 to the CANCEL, and repeats it for each CANCEL copy; it cannot be copied", d.name)
		}
		return fmt.Errorf("diago %q: @retransmit: %s sent no %s to copy", d.name, d.name, stepWhat(step))
	}
	// The message's own transport decides: a Route with transport=tcp sends
	// a request over TCP whatever the participant says (RFC 3261 §17.1.1.2).
	if t := orig.msg.Transport(); !strings.EqualFold(t, types.TransportUDP) {
		return fmt.Errorf("diago %q: @retransmit needs UDP, this %s went over %s", d.name, stepWhat(step), t)
	}
	timer := time.NewTimer(time.Until(due))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return ctx.Err()
	}

	var wire sip.Message
	switch m := orig.msg.(type) {
	case *sip.Request:
		cp := m.Clone()
		// No client options: a copy through the client keeps its Via.
		err = d.client.WriteRequest(cp, func(*sipgo.Client, *sip.Request) error { return nil })
		wire = cp
	case *sip.Response:
		cp := m.Clone()
		err = d.server.WriteResponse(cp)
		wire = cp
	}
	if err != nil {
		return fmt.Errorf("diago %q: retransmit %s: %w", d.name, stepWhat(step), err)
	}
	entry := outboundLog(wire)
	entry.Retransmit = true
	now := time.Now()
	c.mu.Lock()
	c.logMessage(entry)
	orig.at, c.lastCopyAt = now, now
	c.mu.Unlock()
	req, _ := wire.(*sip.Request)
	res, _ := wire.(*sip.Response)
	d.setLastSent(c, req, res, false)
	d.captureSIPMessage(captureDirectionOutbound, wire)
	return nil
}

// stepWhat names a step's message: its method or status.
func stepWhat(step types.Step) string {
	if step.Type == types.StepTypeResponse {
		return fmt.Sprintf("%d %s", step.StatusCode, step.ExpectedCSeqMethod)
	}
	return step.Method
}

// noteRepeat keeps msg on its call when the transport read the same
// message before: a retransmission, which a @retransmit step may take. It
// is logged and captured here, as the transaction layer absorbs a repeated
// request before any handler and a response's observer may have ended.
func (d *Diago) noteRepeat(msg sip.Message) {
	if !d.countCopies.Load() {
		return
	}
	h := d.wireHash(msg)
	c := d.resolveInboundCall(msgCallID(msg))
	c.mu.Lock()
	if !sighted(&c.inSeen, h) {
		c.mu.Unlock()
		return
	}
	c.repeats = append(c.repeats, &repeatMsg{msg: msg, hash: h})
	entry := d.inboundLog(msg)
	entry.Retransmit = true
	c.logMessage(entry)
	if c.repeatSignal != nil {
		close(c.repeatSignal)
		c.repeatSignal = nil
	}
	c.mu.Unlock()
	d.captureSIPMessage(captureDirectionInbound, msg)
}

func (d *Diago) wireHash(msg sip.Message) uint64 {
	return maphash.String(d.wireSeed, msg.String())
}

// sighted marks h seen and reports whether it was already: a repeat.
func sighted(seen *map[uint64]bool, h uint64) bool {
	if (*seen)[h] {
		return true
	}
	if *seen == nil {
		*seen = make(map[uint64]bool)
	}
	(*seen)[h] = true
	return false
}

// dropRetransmit logs and captures msg, a repeat a later layer drops,
// unless noteRepeat already did.
func (d *Diago) dropRetransmit(c *call, msg sip.Message) {
	if d.countCopies.Load() {
		return
	}
	e := d.inboundLog(msg)
	e.Retransmit = true
	c.mu.Lock()
	c.logMessage(e)
	c.mu.Unlock()
	d.captureSIPMessage(captureDirectionInbound, msg)
}

// expectRepeatOn waits for a retransmission of the kind step, a copy,
// repeats, and takes the oldest such repeat no step took.
func (d *Diago) expectRepeatOn(ctx context.Context, c *call, step types.Step, timeout time.Duration) (types.Step, error) {
	// Validation checks this too; a setup-resolved transport is only known
	// here.
	if t := d.transport(); t != types.TransportUDP {
		return types.Step{}, fmt.Errorf("diago %q: @retransmit needs transport=udp, have %s", d.name, t)
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		c.mu.Lock()
		var got sip.Message
		for _, r := range c.repeats {
			if !r.claimed && c.repeatOf(r, step) {
				r.claimed, got = true, r.msg
				break
			}
		}
		if c.repeatSignal == nil {
			c.repeatSignal = make(chan struct{})
		}
		signal := c.repeatSignal
		c.mu.Unlock()

		switch m := got.(type) {
		case *sip.Request:
			d.captureLastReceivedOn(c, msgCallID(m), m, nil)
			return types.Step{From: step.From, To: step.To, Method: string(m.Method), Type: step.Type}, nil
		case *sip.Response:
			d.captureLastReceivedOn(c, msgCallID(m), nil, m)
			return types.Step{From: step.From, To: step.To, StatusCode: m.StatusCode, Type: step.Type}, nil
		}
		select {
		case <-signal:
		case <-deadline.C:
			return types.Step{}, fmt.Errorf("diago %q: timeout waiting for a retransmitted %s after %v", d.name, stepWhat(step), timeout)
		case <-ctx.Done():
			return types.Step{}, ctx.Err()
		}
	}
}

// repeatedAck reports an ACK c handled before, byte for byte: a
// retransmission answering a repeated 2xx, which reaches no step.
func (d *Diago) repeatedAck(c *call, req *sip.Request) bool {
	h := d.wireHash(req)
	c.mu.Lock()
	defer c.mu.Unlock()
	return sighted(&c.acksSeen, h)
}
