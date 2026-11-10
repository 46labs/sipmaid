package runner

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/endpoint"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
)

// cnMock reports a committed CN on a dynamic payload type.
type cnMock struct {
	*endpoint.Mock
	pt uint8
}

func (m cnMock) CommittedCodecs() []mediapkg.CodecPT {
	return []mediapkg.CodecPT{{Name: "PCMU", PayloadType: 0}, {Name: "CN", PayloadType: m.pt}}
}

// TestCNTypesDynamicPT: CN committed on a dynamic type counts for
// cn_present and cn_generated and not as sound; the same type without CN
// committed is opaque audio.
func TestCNTypesDynamicPT(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		ep   endpoint.Endpoint
		cn   bool
	}{
		{name: "CN committed on 118", ep: cnMock{endpoint.NewMock("UAC"), 118}, cn: true},
		{name: "118 not CN", ep: endpoint.NewMock("UAC")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := mediapkg.New("UAC")
			c.SetCNTypes(cnTypes(tt.ep)...)
			c.Start()
			// RFC 3389 §3: noise level plus reflection coefficients; not a
			// multiple of four, so not read as telephone-events.
			pkt := &rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 118, SSRC: 1}, Payload: make([]byte, 65)}
			c.OnRTPRead(pkt, time.Now())
			c.OnRTPWrite(pkt, time.Now())
			c.Stop()
			stats := c.Stats()
			assert.Equal(t, tt.cn, stats.CNDetected)
			assert.Equal(t, tt.cn, stats.CNSent)
			assert.Equal(t, tt.cn, stats.FirstSoundRecv.IsZero())
		})
	}
}
