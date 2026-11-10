package audio

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

// oggPage builds one Ogg page with the given packets; a trailing packet
// may be left open (continued on the next page) by passing open=true.
func oggPage(seq uint32, continued, open bool, packets ...[]byte) []byte {
	var lacing, body []byte
	for i, p := range packets {
		for len(p) >= 255 {
			lacing = append(lacing, 255)
			body = append(body, p[:255]...)
			p = p[255:]
		}
		// An open final packet ended on a 255 segment above; it gets no
		// terminating lacing value on this page.
		if !open || i != len(packets)-1 || len(p) != 0 {
			lacing = append(lacing, byte(len(p)))
			body = append(body, p...)
		}
	}
	hdr := make([]byte, 27, 27+len(lacing)+len(body))
	copy(hdr, "OggS")
	if continued {
		hdr[5] |= 0x01
	}
	binary.LittleEndian.PutUint32(hdr[18:], seq)
	hdr[26] = byte(len(lacing))
	return append(append(hdr, lacing...), body...)
}

func TestOpusPacketsAsset(t *testing.T) {
	t.Parallel()
	f, err := os.Open("../../audio/tone-1khz.opus")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	pkts, err := OpusPackets(f)
	if err != nil {
		t.Fatal(err)
	}
	// One second of 20 ms frames plus the encoder's pre-skip.
	if len(pkts) < 50 || len(pkts) > 52 {
		t.Fatalf("got %d packets, want about 50", len(pkts))
	}
	for i, p := range pkts {
		if len(p) < 3 {
			t.Fatalf("packet %d is %d bytes, which reads as silence", i, len(p))
		}
	}
}

func TestOpusPacketsLacing(t *testing.T) {
	t.Parallel()
	head := []byte("OpusHead\x01\x02\x38\x01\x80\xbb\x00\x00\x00\x00\x00")
	tags := []byte("OpusTags\x00\x00\x00\x00\x00\x00\x00\x00")
	big := bytes.Repeat([]byte{0xab}, 600) // spans three lacing values
	a, b := []byte{1, 2, 3}, []byte{4, 5}
	// Page 1: headers. Page 2: a, then the first 255 bytes of big left open
	// (an open packet ends a page on a 255 segment). Page 3: the rest, b.
	stream := append(oggPage(0, false, false, head, tags), oggPage(1, false, true, a, big[:255])...)
	stream = append(stream, oggPage(2, true, false, big[255:], b)...)

	pkts, err := OpusPackets(bytes.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	if len(pkts) != 3 {
		t.Fatalf("got %d packets, want 3", len(pkts))
	}
	if !bytes.Equal(pkts[0], a) || !bytes.Equal(pkts[1], big) || !bytes.Equal(pkts[2], b) {
		t.Fatalf("packets reassembled wrong: %d %d %d bytes", len(pkts[0]), len(pkts[1]), len(pkts[2]))
	}

	// A zero-length packet (lacing 0) is dropped, not sent as empty RTP.
	withEmpty := append(oggPage(0, false, false, head, tags), oggPage(1, false, false, []byte{}, a)...)
	pkts, err = OpusPackets(bytes.NewReader(withEmpty))
	if err != nil {
		t.Fatal(err)
	}
	if len(pkts) != 1 || !bytes.Equal(pkts[0], a) {
		t.Fatalf("got %d packets, want only the non-empty one", len(pkts))
	}
}

func TestOpusPacketsRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"not ogg", []byte("RIFF....")},
		{"no headers", oggPage(0, false, false, []byte{1, 2, 3})},
		{"truncated", oggPage(0, false, false, []byte("OpusHead"), []byte("OpusTags"))[:20]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := OpusPackets(bytes.NewReader(tt.data)); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}
