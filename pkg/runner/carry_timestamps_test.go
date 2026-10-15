package runner

import (
	"testing"
	"time"

	"github.com/pion/rtp"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
)

func TestCarryTimestamps(t *testing.T) {
	collector := func(name string) *mediapkg.Collector {
		c := mediapkg.New(name)
		c.OnRTPRead(&rtp.Packet{Header: rtp.Header{Version: 2, SSRC: 7, SequenceNumber: 1, Timestamp: 160}, Payload: make([]byte, 160)}, time.Now())
		return c
	}
	prev := map[string]*mediapkg.Collector{"UAC": collector("UAC"), "UAS": collector("UAS")}

	got := carryTimestamps(prev, map[string]bool{"UAS": true})
	if len(got["UAC"]) != 1 {
		t.Errorf("UAC state = %v, want its SSRC carried", got["UAC"])
	}
	if _, ok := got["UAS"]; ok {
		t.Errorf("UAS took part in a BYE; its state was carried: %v", got["UAS"])
	}
	if got := carryTimestamps(nil, nil); len(got) != 0 {
		t.Errorf("no previous collectors: got %v", got)
	}
}
