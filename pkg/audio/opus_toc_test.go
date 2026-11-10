package audio

import (
	"os"
	"testing"
	"time"
)

func TestOpusPacketDuration(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		pkt  []byte
		want time.Duration
		err  bool
	}{
		{"silk nb 20ms code 0", []byte{0x08, 0x00}, 20 * time.Millisecond, false}, // config 1, code 0
		{"silk nb 60ms", []byte{0x18, 0x00}, 60 * time.Millisecond, false},        // config 3
		{"silk nb 20ms code 1 two frames", []byte{0x09, 0x00}, 40 * time.Millisecond, false},
		{"hybrid swb 10ms", []byte{0x60, 0x00}, 10 * time.Millisecond, false},                        // config 12
		{"celt fb 20ms", []byte{0xf8, 0x00}, 20 * time.Millisecond, false},                           // config 31
		{"celt fb 2.5ms code 3 four frames", []byte{0xe3, 0x04, 0x00}, 10 * time.Millisecond, false}, // config 28
		{"code 3 missing count", []byte{0xe3}, 0, true},
		{"code 3 zero frames", []byte{0xe3, 0x00}, 0, true},
		{"too long", []byte{0x1b, 0x03}, 0, true}, // 60 ms × 3 = 180 ms
		{"empty", nil, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := OpusPacketDuration(tt.pkt)
			if (err != nil) != tt.err {
				t.Fatalf("err = %v, want error %v", err, tt.err)
			}
			if got != tt.want {
				t.Fatalf("duration = %s, want %s", got, tt.want)
			}
		})
	}
}

// The checked-in tone is 20 ms packets, one second in all.
func TestOpusPacketDurationAsset(t *testing.T) {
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
	var total time.Duration
	for _, p := range pkts {
		d, err := OpusPacketDuration(p)
		if err != nil {
			t.Fatal(err)
		}
		if d != 20*time.Millisecond {
			t.Fatalf("packet duration %s, want 20ms", d)
		}
		total += d
	}
	if total < 950*time.Millisecond || total > 1100*time.Millisecond {
		t.Fatalf("total %s, want about one second", total)
	}
}
