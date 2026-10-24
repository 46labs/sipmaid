package endpoint

import (
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/pion/rtp"
)

func inboxPkt(seq uint16) inboxPacket {
	return inboxPacket{raw: []byte{byte(seq)}, pkt: &rtp.Packet{Header: rtp.Header{SequenceNumber: seq}}}
}

// deliver hands b a packet read under its current windows.
func deliver(b *rtpInbox, p inboxPacket) { b.deliver(p, b.generation()) }

// readSeqs reads until the inbox reports a timeout.
func readSeqs(t *testing.T, b *rtpInbox) []uint16 {
	t.Helper()
	var got []uint16
	buf := make([]byte, 8)
	for {
		var pkt rtp.Packet
		n, err := b.read(buf, &pkt)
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
			name: "read before a window opened is not queued in it",
			run: func(b *rtpInbox) {
				gen := b.generation()
				b.window()
				b.deliver(inboxPkt(1), gen)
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
