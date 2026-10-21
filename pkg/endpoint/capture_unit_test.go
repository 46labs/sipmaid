package endpoint

import (
	"bytes"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/capture"
	"github.com/46labs/sipmaid/pkg/types"
)

// pcapHeaderLen is the libpcap classic global file header (24 bytes).
// Used to distinguish "writer was set but nothing was written" from
// "at least one packet record was written."
const pcapHeaderLen = 24

func TestTransportIsUDP(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want bool
	}{
		{"", true},
		{"udp", true},
		{"UDP", true},
		{"Udp", true},
		{"tcp", false},
		{"tls", false},
		{"ws", false},
		{"wss", false},
		{"unknown", false},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			t.Parallel()
			d := &Diago{cfg: types.Participant{Transport: c.in}}
			assert.Equal(t, c.want, d.transport() == types.TransportUDP)
		})
	}
}

// newCaptureBuffer returns a Writer backed by an in-memory buffer +
// the buffer so the test can inspect what was written.
func newCaptureBuffer(t *testing.T) (*capture.Writer, *bytes.Buffer) {
	t.Helper()
	buf := &bytes.Buffer{}
	w, err := capture.NewWriter(buf, nil)
	require.NoError(t, err)
	return w, buf
}

// fakeSIPMessage builds a real sip.Request and sets Source/Destination
// so we can drive captureSIPMessage in unit-style tests.
func fakeSIPMessage(t *testing.T, source, dest string) sip.Message {
	t.Helper()
	req := sip.NewRequest(sip.INVITE, sip.Uri{Host: "example.org", Port: 5060})
	req.SetSource(source)
	req.SetDestination(dest)
	return req
}

func TestCaptureSIPMessage_ByTransport(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		transport string
		records   bool
		msg       string
	}{
		{"tls", "tls", false, "TLS transport must not produce SIP capture frames (B1 gate)"},
		{"tcp", "tcp", false, "TCP transport must not produce SIP capture frames (B1 gate)"},
		{"udp", "udp", true, "UDP transport must produce SIP capture frames"},
		// Empty transport defaults to UDP: sipmaid scenarios that omit
		// @participant.X transport=... must still record.
		{"empty", "", true, "empty transport (default UDP) must produce SIP capture frames"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w, buf := newCaptureBuffer(t)

			d := &Diago{cfg: types.Participant{Bind: "127.0.0.1:5060", Transport: tc.transport}}
			d.captureWriter.Store(w)

			msg := fakeSIPMessage(t, "127.0.0.1:5060", "127.0.0.1:5070")
			d.captureSIPMessage(captureDirectionOutbound, msg)
			require.NoError(t, w.Close())

			if tc.records {
				assert.Greater(t, buf.Len(), pcapHeaderLen, tc.msg)
			} else {
				assert.Equal(t, pcapHeaderLen, buf.Len(), tc.msg)
			}
		})
	}
}

func TestCaptureSIPMessage_NoWriter_NoOp(t *testing.T) {
	t.Parallel()
	d := &Diago{cfg: types.Participant{Bind: "127.0.0.1:5060", Transport: "udp"}}
	// captureWriter intentionally not set.

	msg := fakeSIPMessage(t, "127.0.0.1:5060", "127.0.0.1:5070")
	// Must not panic when no writer is set.
	d.captureSIPMessage(captureDirectionOutbound, msg)
}

// The d.cfg.Bind fallback for outbound responses (NewResponseFromRequest
// sets only Destination) is covered by the integration test
// TestDiagoCapture_SIPMessages_RecordedToPcap, which exercises the
// full UAS 200 OK path. A unit test trying to construct a sip.Request
// with an empty Source() can't replicate the path because sipgo's
// Request.Source() falls back to the Via host when src is unset.

func TestCaptureRTPAndRTCP_SRTPActive_Skipped(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		capture func(d *Diago)
		msg     string
	}{
		// captureRTP must short-circuit before reaching the mediaSess check when
		// SRTP is active. A nil packet is fine: the SRTP gate runs before any
		// packet dereference.
		{"rtp", func(d *Diago) { d.captureRTP(captureDirectionOutbound, nil, time.Time{}) },
			"SRTP scenarios must not produce RTP capture frames (B2 gate)"},
		{"rtcp", func(d *Diago) { d.captureRTCP(captureDirectionInbound, nil, time.Time{}) },
			"SRTP scenarios must not produce RTCP capture frames (B2 gate)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w, buf := newCaptureBuffer(t)
			d := &Diago{cfg: types.Participant{Bind: "127.0.0.1:5060", Transport: "udp", SRTP: "sdes"}}
			d.captureWriter.Store(w)

			tc.capture(d)
			require.NoError(t, w.Close())
			assert.Equal(t, pcapHeaderLen, buf.Len(), tc.msg)
		})
	}
}
