package runner

import (
	"crypto/tls"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// TestAssertionContext: a controlled receiver's last received message, the
// sender's last sent one toward a DUT, and between two controlled endpoints
// the sender's for a request (the receiver never consumes it) and the
// receiver's for a response.
func TestAssertionContext(t *testing.T) {
	t.Parallel()

	uac, uas := endpoint.NewMock("UAC"), endpoint.NewMock("UAS")
	uac.SetLastSent(nil, []byte("uac sent"))
	uac.SetLastReceived(nil, []byte("uac received"))
	uas.SetLastSent(nil, []byte("uas sent"))
	uas.SetLastReceived(nil, []byte("uas stale"))
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, variables.New())
	tests := []struct {
		name string
		step types.Step
		want string
	}{
		{"request between controlled reads the sender", types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}, "uac sent"},
		{"response between controlled reads the receiver", types.Step{From: "UAS", To: "UAC", StatusCode: 200, Type: types.StepTypeResponse}, "uac received"},
		{"request from the DUT reads the receiver", types.Step{From: "DUT", To: "UAS", Method: "INVITE", Type: types.StepTypeSend}, "uas stale"},
		{"request toward the DUT reads the sender", types.Step{From: "UAS", To: "DUT", Method: "BYE", Type: types.StepTypeSend}, "uas sent"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, body := r.getAssertionContext(tc.step)
			assert.Equal(t, tc.want, string(body))
		})
	}

	tlsUAC, tlsUAS := tlsMock{uac}, tlsMock{uas}
	r = New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": tlsUAC, "UAS": tlsUAS}, variables.New())
	for _, tc := range tests {
		t.Run("tls "+tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, r.getTransportContext(tc.step).TLS.ServerName)
		})
	}
}

// tlsMock reports which side of the connection a TLS check read.
type tlsMock struct{ *endpoint.Mock }

func (m tlsMock) LastSentTransport() endpoint.TransportContext {
	return endpoint.TransportContext{TLS: &tls.ConnectionState{ServerName: string(m.LastSentBody())}}
}

func (m tlsMock) LastReceivedTransport() endpoint.TransportContext {
	return endpoint.TransportContext{TLS: &tls.ConnectionState{ServerName: string(m.LastReceivedBody())}}
}

// TestRTCPMuxStatsAudioOnly: a=rtcp-mux under video does not count as the
// audio section's, which is what the transport follows.
func TestRTCPMuxStatsAudioOnly(t *testing.T) {
	t.Parallel()

	uac := endpoint.NewMock("UAC")
	r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAC": uac}, variables.New())
	audio := "v=0\r\nm=audio 4000 RTP/AVP 0\r\na=rtcp-mux\r\n"
	videoOnly := "v=0\r\nm=audio 4000 RTP/AVP 0\r\nm=video 4002 RTP/AVP 96\r\na=rtcp-mux\r\n"
	uac.SetLocalNegotiatedSDP([]byte(audio))
	uac.SetRemoteNegotiatedSDP([]byte(videoOnly))
	stats := r.getCollectorStats("UAC")
	assert.True(t, stats.LocalSDPRTCPMux)
	assert.False(t, stats.RemoteSDPRTCPMux)
}
