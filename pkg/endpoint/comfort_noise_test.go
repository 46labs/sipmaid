package endpoint

import (
	"strings"
	"testing"

	"github.com/46labs/sipmaid/pkg/types"
)

func sdpLines(lines ...string) []byte {
	return []byte(strings.Join(lines, "\r\n") + "\r\n")
}

var cnSession = []string{"v=0", "o=- 1 1 IN IP4 127.0.0.1", "s=-", "c=IN IP4 127.0.0.1", "t=0 0"}

func cnBody(media string, attrs ...string) []byte {
	return sdpLines(append(append(append([]string{}, cnSession...), media), attrs...)...)
}

var (
	plainOffer = cnBody("m=audio 4000 RTP/AVP 0 8 101",
		"a=rtpmap:0 PCMU/8000", "a=rtpmap:8 PCMA/8000", "a=rtpmap:101 telephone-event/8000", "a=fmtp:101 0-16", "a=sendrecv")
	cnOffer = cnBody("m=audio 4000 RTP/AVP 0 8 13 101",
		"a=rtpmap:0 PCMU/8000", "a=rtpmap:8 PCMA/8000", "a=rtpmap:13 CN/8000", "a=rtpmap:101 telephone-event/8000", "a=fmtp:101 0-16", "a=sendrecv")
	dynamicCNOffer = cnBody("m=audio 4000 RTP/AVP 0 118 101",
		"a=rtpmap:0 PCMU/8000", "a=rtpmap:118 CN/8000", "a=rtpmap:101 telephone-event/8000", "a=sendrecv")
)

func TestWithCN(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		cn    bool
		role  SDPRole
		body  []byte
		offer []byte
		want  []byte
	}{
		{name: "off leaves the offer", role: SDPRoleOffer, body: plainOffer, want: plainOffer},
		{name: "offer adds 13 before telephone-event", cn: true, role: SDPRoleOffer, body: plainOffer, want: cnOffer},
		{name: "offer already carrying CN is unchanged", cn: true, role: SDPRoleOffer, body: cnOffer, want: cnOffer},
		{name: "answer to a CN offer adds it", cn: true, role: SDPRoleAnswer, body: plainOffer, offer: cnOffer, want: cnOffer},
		{name: "answer to an offer without CN drops it", cn: true, role: SDPRoleAnswer, body: cnOffer, offer: plainOffer, want: plainOffer},
		{
			name: "answer to a dynamic CN keeps its type", cn: true, role: SDPRoleAnswer, body: plainOffer, offer: dynamicCNOffer,
			want: cnBody("m=audio 4000 RTP/AVP 0 8 118 101",
				"a=rtpmap:0 PCMU/8000", "a=rtpmap:8 PCMA/8000", "a=rtpmap:118 CN/8000", "a=rtpmap:101 telephone-event/8000", "a=fmtp:101 0-16", "a=sendrecv"),
		},
		{
			name: "dynamic CN on a type this side uses is left out", cn: true, role: SDPRoleAnswer, body: plainOffer,
			offer: cnBody("m=audio 4000 RTP/AVP 0 101", "a=rtpmap:0 PCMU/8000", "a=rtpmap:101 CN/8000"),
			want:  plainOffer,
		},
		{
			name: "CN outside the dynamic range is not CN", cn: true, role: SDPRoleAnswer, body: plainOffer,
			offer: cnBody("m=audio 4000 RTP/AVP 0 200", "a=rtpmap:0 PCMU/8000", "a=rtpmap:200 CN/8000"),
			want:  plainOffer,
		},
		{
			name: "answer lists CN where the offer does", cn: true, role: SDPRoleAnswer, body: plainOffer,
			offer: cnBody("m=audio 4000 RTP/AVP 0 8 101 13",
				"a=rtpmap:0 PCMU/8000", "a=rtpmap:8 PCMA/8000", "a=rtpmap:101 telephone-event/8000", "a=rtpmap:13 CN/8000", "a=sendrecv"),
			want: cnBody("m=audio 4000 RTP/AVP 0 8 101 13",
				"a=rtpmap:0 PCMU/8000", "a=rtpmap:8 PCMA/8000", "a=rtpmap:101 telephone-event/8000", "a=rtpmap:13 CN/8000", "a=fmtp:101 0-16", "a=sendrecv"),
		},
		{
			name: "answer skips offered formats it does not carry", cn: true, role: SDPRoleAnswer, body: plainOffer,
			offer: cnBody("m=audio 4000 RTP/AVP 0 13 18 8 101",
				"a=rtpmap:0 PCMU/8000", "a=rtpmap:13 CN/8000", "a=rtpmap:18 G729/8000", "a=rtpmap:8 PCMA/8000", "a=rtpmap:101 telephone-event/8000", "a=sendrecv"),
			want: cnBody("m=audio 4000 RTP/AVP 0 13 8 101",
				"a=rtpmap:0 PCMU/8000", "a=rtpmap:13 CN/8000", "a=rtpmap:8 PCMA/8000", "a=rtpmap:101 telephone-event/8000", "a=fmtp:101 0-16", "a=sendrecv"),
		},
		{
			name: "no telephone-event appends after the codecs", cn: true, role: SDPRoleOffer,
			body: cnBody("m=audio 4000 RTP/AVP 0", "a=rtpmap:0 PCMU/8000", "a=sendrecv"),
			want: cnBody("m=audio 4000 RTP/AVP 0 13", "a=rtpmap:0 PCMU/8000", "a=rtpmap:13 CN/8000", "a=sendrecv"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &Diago{cfg: types.Participant{CN: tt.cn}}
			if got := d.withCN(tt.body, tt.role, tt.offer); string(got) != string(tt.want) {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestCNCodecFilter(t *testing.T) {
	t.Parallel()

	// @sdp.codec runs after the CN edit: naming CN keeps it, leaving it out drops it.
	keep := string(applySDP(cnOffer, &types.SDPConfig{Codecs: []string{"PCMU", "CN"}}))
	if !strings.Contains(keep, "m=audio 4000 RTP/AVP 0 13\r\n") || !strings.Contains(keep, "a=rtpmap:13 CN/8000") {
		t.Errorf("codec PCMU,CN dropped CN:\n%s", keep)
	}
	drop := applySDP(cnOffer, &types.SDPConfig{Codecs: []string{"PCMU"}})
	if sdpCNPT(drop) >= 0 {
		t.Errorf("codec PCMU kept CN:\n%s", drop)
	}
}

func TestNegotiatedCN(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		active, committed []byte
		want              int
	}{
		{name: "both carry 13", active: cnOffer, committed: cnOffer, want: 13},
		{name: "peer's dynamic type", active: cnOffer, committed: dynamicCNOffer, want: 118},
		{name: "peer without CN", active: cnOffer, committed: plainOffer, want: -1},
		{name: "this side without CN", active: plainOffer, committed: cnOffer, want: -1},
		{name: "nothing committed", active: cnOffer, want: -1},
		{
			name: "explicit mono channel", active: cnOffer, want: 119,
			committed: cnBody("m=audio 4000 RTP/AVP 0 119", "a=rtpmap:0 PCMU/8000", "a=rtpmap:119 CN/8000/1"),
		},
		{
			name: "rejected audio", active: cnOffer, want: -1,
			committed: cnBody("m=audio 0 RTP/AVP 0 13", "a=rtpmap:0 PCMU/8000", "a=rtpmap:13 CN/8000"),
		},
		{
			name: "CN at another rate", active: cnOffer, want: -1,
			committed: cnBody("m=audio 4000 RTP/AVP 0 119", "a=rtpmap:0 PCMU/8000", "a=rtpmap:119 CN/16000"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := negotiatedCN(tt.active, tt.committed); got != tt.want {
				t.Errorf("negotiatedCN = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestContinuityIgnoresCN: a re-offer that drops or remaps CN continues
// the media of a kept SDES key; CN is not one of diago's codecs.
func TestContinuityIgnoresCN(t *testing.T) {
	t.Parallel()

	key := "a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:WVNfX19zZW1jdGwgKCkgewkyMjA7fQp9CnVubGVz"
	sdes := func(media string, attrs ...string) []byte {
		b := cnBody(strings.Replace(media, "RTP/AVP", "RTP/SAVP", 1), attrs...)
		return append(b, []byte(key+"\r\n")...)
	}
	committed := sdes("m=audio 4000 RTP/AVP 0 13", "a=rtpmap:0 PCMU/8000", "a=rtpmap:13 CN/8000")
	active := committed
	for name, next := range map[string][]byte{
		"dropped":  sdes("m=audio 4000 RTP/AVP 0", "a=rtpmap:0 PCMU/8000"),
		"remapped": sdes("m=audio 4000 RTP/AVP 0 118", "a=rtpmap:0 PCMU/8000", "a=rtpmap:118 CN/8000"),
	} {
		if !peerContinues(next, committed, active, "pcmu", false, false) {
			t.Errorf("CN %s: media does not continue", name)
		}
	}
}
