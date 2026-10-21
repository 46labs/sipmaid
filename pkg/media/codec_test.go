package media

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEvaluateRTPCodec(t *testing.T) {
	g711 := []byte("m=audio 4000 RTP/AVP 0 8 101\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\na=rtpmap:101 telephone-event/8000\r\n")
	multi := []byte("v=0\r\ns=-\r\nm=audio 4000 RTP/AVP 96\r\na=rtpmap:96 G729/8000\r\nm=video 4002 RTP/AVP 96\r\na=rtpmap:96 opus/48000\r\n")
	opus := []byte("m=audio 4000 RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\n")
	tests := []struct {
		name       string
		codec      string
		recv, sent map[uint8]int
		sdp        []byte
		pass       bool
	}{
		{"PCMA both ways", "PCMA", map[uint8]int{8: 50}, map[uint8]int{8: 49}, g711, true},
		{"CN and DTMF are not audio", "PCMA", map[uint8]int{8: 50, 13: 2, 101: 8}, map[uint8]int{8: 49}, g711, true},
		{"a PCMU packet received fails", "PCMA", map[uint8]int{8: 50, 0: 1}, map[uint8]int{8: 49}, g711, false},
		{"a PCMU packet sent fails", "PCMA", map[uint8]int{8: 50}, map[uint8]int{0: 49}, g711, false},
		{"nothing received fails", "PCMA", nil, map[uint8]int{8: 49}, g711, false},
		{"static type without an rtpmap", "PCMU", map[uint8]int{0: 5}, map[uint8]int{0: 5}, []byte("m=audio 4000 RTP/AVP 0\r\n"), true},
		{"static type the m= line does not list", "PCMU", map[uint8]int{0: 5}, map[uint8]int{0: 5}, []byte("m=audio 4000 RTP/AVP 8\r\n"), false},
		{"bundled video is not audio", "PCMU", map[uint8]int{0: 5, 96: 9}, map[uint8]int{0: 5}, []byte("m=audio 4000 UDP/TLS/RTP/SAVPF 0\r\na=rtpmap:0 PCMU/8000\r\nm=video 4000 UDP/TLS/RTP/SAVPF 96\r\na=rtpmap:96 VP8/90000\r\n"), true},
		{"bundled by group on another port", "PCMU", map[uint8]int{0: 5, 96: 9}, map[uint8]int{0: 5}, []byte("v=0\r\na=group:BUNDLE a v\r\nm=audio 4000 RTP/AVP 0\r\na=mid:a\r\nm=video 4002 RTP/AVP 96\r\na=mid:v\r\n"), true},
		{"a rejected video section's type is stale audio", "PCMU", map[uint8]int{0: 5, 96: 9}, map[uint8]int{0: 5}, []byte("m=audio 4000 RTP/AVP 0\r\nm=video 0 RTP/AVP 96\r\n"), false},
		{"an unbundled video section's type is stale audio", "PCMU", map[uint8]int{0: 5, 96: 9}, map[uint8]int{0: 5}, []byte("m=audio 4000 RTP/AVP 0\r\nm=video 4002 RTP/AVP 96\r\n"), false},
		{"an rtpmap the m= line does not list", "opus", map[uint8]int{96: 5}, map[uint8]int{96: 5}, []byte("m=audio 4000 RTP/AVP 8\r\na=rtpmap:96 opus/48000/2\r\n"), false},
		{"a listed static type is its codec beside a remapped one", "PCMA", map[uint8]int{8: 5}, map[uint8]int{96: 5}, []byte("m=audio 4000 RTP/AVP 96 8\r\na=rtpmap:96 PCMA/8000\r\n"), true},
		{"a static type's codec on another number is not it", "PCMU", map[uint8]int{8: 5}, map[uint8]int{8: 5}, []byte("m=audio 4000 RTP/AVP 0 8\r\n"), false},
		{"dynamic type from the rtpmap", "opus", map[uint8]int{111: 5}, map[uint8]int{111: 5}, opus, true},
		{"unknown codec fails", "G729", map[uint8]int{18: 5}, map[uint8]int{18: 5}, g711, false},
		{"a video section's mapping is not audio's", "opus", map[uint8]int{96: 5}, map[uint8]int{96: 5}, multi, false},
		{"the audio section's mapping counts", "G729", map[uint8]int{96: 5}, map[uint8]int{96: 5}, multi, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := EvaluateRTPCodec(tc.codec, Stats{PayloadRecv: tc.recv, PayloadSent: tc.sent}, TableFromSDP(tc.codec, tc.sdp), TableFromSDP(tc.codec, tc.sdp))
			assert.Equal(t, tc.pass, res.Passed, "%s: %s", res.Actual, res.Error)
		})
	}
}

// TestEvaluateRTPCodecDirections: payload numbers are the receiver's, so a
// number each side maps to a different codec is judged per direction.
func TestEvaluateRTPCodecDirections(t *testing.T) {
	local := []byte("m=audio 4000 RTP/AVP 96\r\na=rtpmap:96 opus/48000/2\r\n")
	remote := []byte("m=audio 4002 RTP/AVP 96\r\na=rtpmap:96 G729/8000\r\n")
	stats := Stats{PayloadRecv: map[uint8]int{96: 5}, PayloadSent: map[uint8]int{96: 5}}
	assert.False(t, EvaluateRTPCodec("opus", stats, TableFromSDP("opus", local), TableFromSDP("opus", remote)).Passed, "sent PT 96 is G729 at the receiver")
	assert.False(t, EvaluateRTPCodec("G729", stats, TableFromSDP("G729", local), TableFromSDP("G729", remote)).Passed, "received PT 96 is opus here")

	// opus is 96 here and 111 at the far end: received on 96, sent on 111.
	far := []byte("m=audio 4002 RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\n")
	split := Stats{PayloadRecv: map[uint8]int{96: 5}, PayloadSent: map[uint8]int{111: 5}}
	assert.True(t, EvaluateRTPCodec("opus", split, TableFromSDP("opus", local), TableFromSDP("opus", far)).Passed)
}

// TestTableFromCodecs: the committed codec list maps the asserted codec,
// and telephone-event, CN and bundled video are not audio.
func TestTableFromCodecs(t *testing.T) {
	codecs := []CodecPT{{"PCMA", 8}, {"PCMU", 0}, {"telephone-event", 101}}
	tbl := TableFromCodecs("pcma", codecs, []uint8{96})
	assert.Equal(t, []uint8{8}, tbl.Want)
	assert.ElementsMatch(t, []uint8{101, 13, 96}, tbl.Skip)
	stats := Stats{PayloadRecv: map[uint8]int{8: 5, 101: 2, 96: 3}, PayloadSent: map[uint8]int{8: 5}}
	assert.True(t, EvaluateRTPCodec("PCMA", stats, tbl, tbl).Passed)
	stats.PayloadRecv[0] = 1
	assert.False(t, EvaluateRTPCodec("PCMA", stats, tbl, tbl).Passed, "a stale PCMU packet fails")
}

// TestRTPCodecRejectsNonAudio: telephone-event and CN are not audio codecs.
func TestRTPCodecRejectsNonAudio(t *testing.T) {
	tbl := TableFromCodecs("telephone-event", []CodecPT{{"telephone-event", 101}}, nil)
	stats := Stats{PayloadRecv: map[uint8]int{101: 3}, PayloadSent: map[uint8]int{101: 3}}
	assert.False(t, EvaluateRTPCodec("telephone-event", stats, tbl, tbl).Passed)
	assert.False(t, EvaluateRTPCodec("CN", stats, tbl, tbl).Passed)
}
