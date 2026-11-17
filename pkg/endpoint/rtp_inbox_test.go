package endpoint

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/pion/rtp"
)

func inboxPkt(seq uint16) inboxPacket {
	return inboxPacket{raw: []byte{byte(seq)}, pkt: &rtp.Packet{Header: rtp.Header{SequenceNumber: seq}}}
}

// deliver hands b a packet that arrived now.
func deliver(b *rtpInbox, p inboxPacket) { b.deliver(p, time.Now()) }

// readSeqs reads until the inbox reports a timeout.
func readSeqs(t *testing.T, b *rtpInbox) []uint16 {
	t.Helper()
	var got []uint16
	buf := make([]byte, 8)
	for {
		var pkt rtp.Packet
		n, _, err := b.read(buf, &pkt)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return got
		}
		if err != nil || n != 1 || buf[0] != byte(pkt.SequenceNumber) {
			t.Fatalf("read: n=%d err=%v buf=%v seq=%d", n, err, buf[:n], pkt.SequenceNumber)
		}
		got = append(got, pkt.SequenceNumber)
	}
}

func TestRTPInbox(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		run  func(b *rtpInbox)
		want []uint16
	}{
		{
			name: "discarded without a window",
			run: func(b *rtpInbox) {
				deliver(b, inboxPkt(1))
				defer b.window()()
			},
		},
		{
			name: "queued in a window",
			run: func(b *rtpInbox) {
				b.window()
				deliver(b, inboxPkt(1))
				deliver(b, inboxPkt(2))
			},
			want: []uint16{1, 2},
		},
		{
			name: "a closed window's unread packets do not reach the next",
			run: func(b *rtpInbox) {
				b.window()()
				release := b.window()
				deliver(b, inboxPkt(1))
				release()
				b.window()
				deliver(b, inboxPkt(2))
			},
			want: []uint16{2},
		},
		{
			name: "arrived in an outer window, read after an inner one opened",
			run: func(b *rtpInbox) {
				b.window()
				at := time.Now()
				release := b.window()
				b.deliver(inboxPkt(1), at)
				release()
				b.deliver(inboxPkt(2), at)
			},
			want: []uint16{1, 2},
		},
		{
			name: "open while another window is open",
			run: func(b *rtpInbox) {
				release := b.window()
				deliver(b, inboxPkt(1))
				b.window()
				release()
				release() // idempotent
				deliver(b, inboxPkt(2))
			},
			want: []uint16{1, 2},
		},
		{
			name: "arrived before a window opened, read in it",
			run: func(b *rtpInbox) {
				at := time.Now().Add(-time.Millisecond)
				b.window()
				b.deliver(inboxPkt(1), at)
				deliver(b, inboxPkt(2))
			},
			want: []uint16{2},
		},
		{
			name: "arrived in a closed window, read in the next",
			run: func(b *rtpInbox) {
				release := b.window()
				at := time.Now()
				release()
				b.window()
				b.deliver(inboxPkt(1), at)
				deliver(b, inboxPkt(2))
			},
			want: []uint16{2},
		},
		{
			name: "full drops the oldest",
			run: func(b *rtpInbox) {
				b.window()
				for i := range inboxDepth + 2 {
					deliver(b, inboxPkt(uint16(i)))
				}
			},
			want: func() []uint16 {
				var w []uint16
				for i := 2; i < inboxDepth+2; i++ {
					w = append(w, uint16(i))
				}
				return w
			}(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b rtpInbox
			tc.run(&b)
			got := readSeqs(t, &b)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// TestRTPInboxCopiesForAWindowOnly: the pump reuses its buffers, so a queued
// packet is a copy, and a packet no window takes costs no copy.
//
//nolint:paralleltest // testing.AllocsPerRun panics in a parallel test
func TestRTPInboxCopiesForAWindowOnly(t *testing.T) {
	var b rtpInbox
	raw, pkt := []byte{1}, &rtp.Packet{Header: rtp.Header{SequenceNumber: 1}}
	if allocs := testing.AllocsPerRun(100, func() { deliver(&b, inboxPacket{raw: raw, pkt: pkt}) }); allocs != 0 {
		t.Fatalf("no window: %v allocations per packet", allocs)
	}
	b.window()
	deliver(&b, inboxPacket{raw: raw, pkt: pkt})
	raw[0], pkt.SequenceNumber = 2, 2 // the pump's next read
	if got := readSeqs(t, &b); !slices.Equal(got, []uint16{1}) {
		t.Fatalf("got %v, want the packet as delivered", got)
	}
}
