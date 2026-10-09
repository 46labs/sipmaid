package endpoint

// recordCursor keeps a recording on the RTP clock. A recorder that writes
// payloads in arrival order drops time for every lost packet and for the
// span a telephone-event occupies, which shifts the phase of everything
// after the gap: five lost packets out of seventy-five score a pure tone
// at 0.27 against itself, the same five as silence at 0.97. The cursor
// says how much silence precedes each packet, and when a packet is late
// or duplicated and should be skipped.
type recordCursor struct {
	have bool
	ssrc uint32
	next uint32 // timestamp the next in-order packet should carry
}

// maxGapFill bounds the silence written for one gap, in samples (one
// second at 8 kHz). A larger jump is a new timeline, not a loss.
const maxGapFill = 8000

// advance accounts for a packet of samples at ts on ssrc and returns the
// samples of silence to write before it, or skip when the packet is late
// or a duplicate.
func (c *recordCursor) advance(ssrc, ts uint32, samples int) (fill int, skip bool) {
	if c.have && ssrc == c.ssrc {
		gap := ts - c.next // wraps for a packet behind the cursor
		switch {
		case gap == 0:
		case gap >= 1<<31:
			return 0, true
		case gap <= maxGapFill:
			fill = int(gap)
		}
	}
	c.have, c.ssrc, c.next = true, ssrc, ts+uint32(samples) //nolint:gosec // samples is a payload length
	return fill, false
}
