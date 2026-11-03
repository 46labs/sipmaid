package media

import (
	"testing"
	"time"

	"github.com/pion/rtp"
)

func TestContinuitySources(t *testing.T) {
	var c Continuity
	for _, ssrc := range []uint32{7, 7, 9, 7} {
		c.Packet(rtp.Header{SSRC: ssrc, SequenceNumber: 1}, time.Now(), 0)
	}
	c.Take()
	got := c.Sources()
	want := []SSRCCount{{SSRC: 7, Packets: 3}, {SSRC: 9, Packets: 1}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("Sources = %v, want %v (Take does not reset it)", got, want)
	}
}

func TestEvaluateSSRCConstant(t *testing.T) {
	tests := []struct {
		name    string
		sources []SSRCCount
		passed  bool
		err     string
	}{
		{name: "one SSRC", sources: []SSRCCount{{SSRC: 7, Packets: 50}}, passed: true},
		{name: "two SSRCs", sources: []SSRCCount{{SSRC: 7, Packets: 50}, {SSRC: 9, Packets: 3}}, err: "2 SSRCs on the call"},
		{name: "zero SSRC", sources: []SSRCCount{{SSRC: 0, Packets: 50}}, err: "SSRC is zero"},
		{name: "none received", sources: []SSRCCount{}, err: "no RTP received on the call"},
		{name: "not tracked", err: "the call's RTP is not tracked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := EvaluateCheck("ssrc_constant", Stats{Sources: tt.sources})
			if res.Passed != tt.passed || res.Error != tt.err {
				t.Errorf("passed=%v error=%q, want %v %q", res.Passed, res.Error, tt.passed, tt.err)
			}
		})
	}
}
