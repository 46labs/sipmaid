package endpoint

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const keyA = "a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:FsK/hA/9G8e8R5Rq/8wVpJivhsWoYZMCQKsdpmJ7"

func desc(lines ...string) []byte {
	return []byte(strings.Join(lines, "\r\n") + "\r\n")
}

// sdesOffer is a typical sipmaid SDES offer: PCMU, PCMA and telephone-event.
func sdesOffer(dir string) []byte {
	l := []string{"v=0", "o=- 100 100 IN IP4 10.0.0.1", "s=Sip Go Media", "c=IN IP4 10.0.0.1", "t=0 0",
		"m=audio 40000 RTP/SAVP 0 8 101", "a=rtpmap:0 PCMU/8000", "a=rtpmap:8 PCMA/8000",
		"a=rtpmap:101 telephone-event/8000", "a=fmtp:101 0-16", keyA}
	if dir != "" {
		l = append(l, "a="+dir)
	}
	return desc(l...)
}

// sdesAnswer is a peer's answer keeping PCMU and telephone-event.
func sdesAnswer(dir, conn, port, key string) []byte {
	l := []string{"v=0", "o=PeerEdge 7 7 IN IP4 " + conn, "s=PeerEdge", "c=IN IP4 " + conn, "t=0 0",
		"m=audio " + port + " RTP/SAVP 0 101", "a=rtpmap:0 PCMU/8000", "a=rtpmap:101 telephone-event/8000",
		"a=fmtp:101 0-15", "a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:" + key}
	if dir != "" {
		l = append(l, "a="+dir)
	}
	return desc(l...)
}

const keyF = "KGxxUN5PYUWSyGHSb+HSP0d4KiK0cd6pQDnDSaKy"

func TestSDPDirection(t *testing.T) {
	for _, tc := range []struct {
		body []byte
		want string
	}{
		{sdesOffer(""), dirSendrecv},
		{sdesOffer(dirInactive), dirInactive},
		{sdesOffer(dirSendonly), dirSendonly},
		{desc("v=0", "a=recvonly", "m=audio 1 RTP/AVP 0"), dirRecvonly},
		{desc("v=0", "a=recvonly", "m=audio 1 RTP/AVP 0", "a=sendonly"), dirSendonly},
	} {
		assert.Equal(t, tc.want, sdpDirection(tc.body), string(tc.body))
	}
}

func TestSettledDirection(t *testing.T) {
	for _, tc := range []struct {
		offered, answer, want string
		ok                    bool
	}{
		{dirSendrecv, dirSendrecv, dirSendrecv, true},
		{dirInactive, dirInactive, dirInactive, true},
		{dirSendrecv, dirRecvonly, dirSendonly, true},
		{dirSendrecv, dirSendonly, dirRecvonly, true},
		{dirSendonly, dirRecvonly, dirSendonly, true},
		{dirInactive, dirSendrecv, dirSendrecv, false},
		{dirSendonly, dirSendonly, dirRecvonly, false},
		{dirRecvonly, dirRecvonly, dirSendonly, false},
	} {
		got, ok := settledDirection(tc.offered, tc.answer)
		assert.Equal(t, tc.want, got, "%s answered %s", tc.offered, tc.answer)
		assert.Equal(t, tc.ok, ok, "%s answered %s", tc.offered, tc.answer)
	}
}

func TestSameMedia(t *testing.T) {
	committed := sdesAnswer("", "10.0.0.2", "50000", keyF)
	for _, tc := range []struct {
		name string
		next []byte
		want bool
	}{
		{"hold", sdesAnswer(dirInactive, "10.0.0.2", "50000", keyF), true},
		{"resume", sdesAnswer(dirSendrecv, "10.0.0.2", "50000", keyF), true},
		{"new key", sdesAnswer(dirInactive, "10.0.0.2", "50000", "AFjSIYM01TZteoiVwn6yulRs0CRlE0DFrU+nHmUi"), false},
		{"new address", sdesAnswer(dirInactive, "10.0.0.3", "50000", keyF), false},
		{"new port", sdesAnswer(dirInactive, "10.0.0.2", "50002", keyF), false},
		{"codec dropped", desc("v=0", "o=PeerEdge 7 8 IN IP4 10.0.0.2", "s=PeerEdge", "c=IN IP4 10.0.0.2", "t=0 0",
			"m=audio 50000 RTP/SAVP 101", "a=rtpmap:101 telephone-event/8000",
			"a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:"+keyF), false},
		{"other codec added this side does not have", desc("v=0", "o=PeerEdge 7 8 IN IP4 10.0.0.2", "s=PeerEdge", "c=IN IP4 10.0.0.2", "t=0 0",
			"m=audio 50000 RTP/SAVP 0 9 101", "a=rtpmap:0 PCMU/8000", "a=rtpmap:9 G722/8000", "a=rtpmap:101 telephone-event/8000",
			"a=fmtp:101 0-15", "a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:"+keyF), true},
		{"payload type moved", []byte(strings.Replace(strings.Replace(string(sdesAnswer(dirInactive, "10.0.0.2", "50000", keyF)),
			"RTP/SAVP 0 101", "RTP/SAVP 0 96", 1), "a=rtpmap:101 telephone-event/8000\r\na=fmtp:101 0-15", "a=rtpmap:96 telephone-event/8000\r\na=fmtp:96 0-15", 1)), false},
		{"fmtp changed", []byte(strings.Replace(string(sdesAnswer(dirInactive, "10.0.0.2", "50000", keyF)), "a=fmtp:101 0-15", "a=fmtp:101 0-11", 1)), false},
		{"clock rate changed", []byte(strings.Replace(string(sdesAnswer(dirInactive, "10.0.0.2", "50000", keyF)), "a=rtpmap:0 PCMU/8000", "a=rtpmap:0 PCMU/16000", 1)), false},
		{"an unused crypto alternative added", desc(append(strings.Split(strings.TrimSpace(string(sdesAnswer(dirInactive, "10.0.0.2", "50000", keyF))), "\r\n"),
			"a=crypto:2 AES_CM_128_HMAC_SHA1_32 inline:AFjSIYM01TZteoiVwn6yulRs0CRlE0DFrU+nHmUi")...), true},
		{"rtcp-mux added", desc(append(strings.Split(strings.TrimSpace(string(committed)), "\r\n"), "a=rtcp-mux")...), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, sameMedia(tc.next, committed, sdesOffer("")))
		})
	}
}

func TestKeptRender(t *testing.T) {
	o := &mediaOwner{active: sdesOffer(""), committed: sdesAnswer("", "10.0.0.2", "50000", keyF)}
	held := string(o.keptRender(dirInactive))
	assert.Contains(t, held, keyA, "the key is the one in use")
	assert.Contains(t, held, "m=audio 40000 RTP/SAVP 0 101\r\n", "narrowed to what was negotiated")
	assert.NotContains(t, held, "PCMA")
	assert.Contains(t, held, "a=inactive")
	assert.Equal(t, dirInactive, sdpDirection([]byte(held)))

	resumed := o.keptRender(dirSendrecv)
	assert.Equal(t, dirSendrecv, sdpDirection(resumed))
	assert.NotContains(t, string(resumed), "a=inactive")
}

func TestStampOrigin(t *testing.T) {
	o := &mediaOwner{}
	origin := func(b []byte) string {
		for _, l := range strings.Split(string(b), "\r\n") {
			if strings.HasPrefix(l, "o=") {
				return l
			}
		}
		return ""
	}
	require.Equal(t, "o=- 100 100 IN IP4 10.0.0.1", origin(o.stampOrigin(sdesOffer(""))), "the first body sets the call's origin")
	assert.Equal(t, "o=- 100 101 IN IP4 10.0.0.1", origin(o.stampOrigin(sdesOffer(""))), "a kept render goes one ahead")
	fork := []byte(strings.Replace(string(sdesOffer("")), "o=- 100 100", "o=- 555 101", 1))
	assert.Equal(t, "o=- 100 102 IN IP4 10.0.0.1", origin(o.stampOrigin(fork)), "a fork behind the call's version, with another session ID, does not show")
	ahead := []byte(strings.Replace(string(sdesOffer("")), "o=- 100 100", "o=- 100 140", 1))
	assert.Equal(t, "o=- 100 140 IN IP4 10.0.0.1", origin(o.stampOrigin(ahead)), "a render ahead keeps its version")
}

func TestWithin(t *testing.T) {
	for _, tc := range []struct {
		dir, base string
		want      bool
	}{
		{dirInactive, dirSendrecv, true},
		{dirSendrecv, dirSendrecv, true},
		{dirSendonly, dirSendrecv, true},
		{dirSendrecv, dirRecvonly, false},
		{dirSendrecv, dirInactive, false},
		{dirInactive, dirInactive, true},
		{dirRecvonly, dirSendonly, false},
	} {
		assert.Equal(t, tc.want, within(tc.dir, tc.base), "%s within %s", tc.dir, tc.base)
	}
}

func TestStampOriginAnswererOwnsItsID(t *testing.T) {
	// diago took the offerer's session ID 7 from RemoteSDP before rendering.
	o := &mediaOwner{committed: sdesAnswer("", "10.0.0.2", "50000", keyF)}
	answer := []byte(strings.Replace(string(sdesOffer("")), "o=- 100 100", "o=- 7 8", 1))
	id, ok := originID(o.stampOrigin(answer))
	require.True(t, ok)
	assert.NotEqual(t, uint64(7), id, "the answer's origin is not the offerer's")
	next, _ := originID(o.stampOrigin(answer))
	assert.Equal(t, id, next, "and stays the call's")
}
