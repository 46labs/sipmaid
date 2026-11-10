package endpoint

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/sdp"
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
	t.Parallel()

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
		assert.Equal(t, tc.want, sdp.Direction(tc.body), string(tc.body))
	}
}

func TestSettledDirection(t *testing.T) {
	t.Parallel()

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
	t.Parallel()

	committed := sdesAnswer("", "10.0.0.2", "50000", keyF)
	answer := func(edit func(string) string) []byte {
		return []byte(edit(string(sdesAnswer(dirInactive, "10.0.0.2", "50000", keyF))))
	}
	withLine := func(body []byte, line string) []byte {
		return desc(append(strings.Split(strings.TrimSpace(string(body)), "\r\n"), line)...)
	}
	// FreeSWITCH offered first, with rtcp-mux, CN and crypto tag 7; sipmaid
	// answered without rtcp-mux; FreeSWITCH's answer to the hold narrows
	// the codecs and changes its key (cert 11411).
	fsOffer := desc("v=0", "o=PeerEdge 1 2 IN IP4 10.0.0.2", "s=PeerEdge", "c=IN IP4 10.0.0.2", "t=0 0",
		"m=audio 50000 RTP/SAVP 0 8 101 13", "a=rtpmap:0 PCMU/8000", "a=rtpmap:8 PCMA/8000",
		"a=rtpmap:101 telephone-event/8000", "a=fmtp:101 0-15", "a=rtpmap:13 CN/8000", "a=rtcp-mux",
		"a=crypto:7 AES_CM_128_HMAC_SHA1_80 inline:"+keyF, "a=ptime:20", "a=rtcp:50001", "a=sendrecv")
	ourAnswer := []byte(strings.Replace(string(sdesOffer("")), "a=crypto:1 ", "a=crypto:7 ", 1))
	// With opus offered, FreeSWITCH adds telephone-event at 48000 Hz beside
	// 8000 Hz; its answer to the hold keeps the 8000 Hz one (pee #1289).
	fsOfferTwoRates := []byte(strings.NewReplacer("RTP/SAVP 0 8 101 13", "RTP/SAVP 0 8 101 13 103",
		"a=rtpmap:13 CN/8000", "a=rtpmap:13 CN/8000\r\na=rtpmap:103 telephone-event/48000\r\na=fmtp:103 0-15").Replace(string(fsOffer)))
	fsHoldAnswer := desc("v=0", "o=PeerEdge 1 5 IN IP4 10.0.0.2", "s=PeerEdge", "c=IN IP4 10.0.0.2", "t=0 0",
		"m=audio 50000 RTP/SAVP 0 101", "a=rtpmap:0 PCMU/8000", "a=rtpmap:101 telephone-event/8000", "a=fmtp:101 0-15",
		"a=ptime:20", "a=crypto:7 AES_CM_128_HMAC_SHA1_80 inline:AFjSIYM01TZteoiVwn6yulRs0CRlE0DFrU+nHmUi",
		"a=rtcp:50001", "a=inactive")
	for _, tc := range []struct {
		name                        string
		next, committed, active     []byte
		inUse                       string
		mux                         bool
		same, peerOffer, peerAnswer bool
	}{
		{name: "hold", next: sdesAnswer(dirInactive, "10.0.0.2", "50000", keyF), same: true, peerOffer: true, peerAnswer: true},
		{name: "resume", next: sdesAnswer(dirSendrecv, "10.0.0.2", "50000", keyF), same: true, peerOffer: true, peerAnswer: true},
		{name: "new key", next: sdesAnswer(dirInactive, "10.0.0.2", "50000", "AFjSIYM01TZteoiVwn6yulRs0CRlE0DFrU+nHmUi"), peerOffer: true, peerAnswer: true},
		{name: "an alternative before the tag in use", next: func() []byte {
			b := sdesAnswer(dirInactive, "10.0.0.2", "50000", keyF)
			return []byte(strings.Replace(string(b), "a=crypto:1 ", "a=crypto:2 AES_CM_128_HMAC_SHA1_32 inline:AFjSIYM01TZteoiVwn6yulRs0CRlE0DFrU+nHmUi\r\na=crypto:1 ", 1))
		}(), same: true, peerOffer: true, peerAnswer: true},
		{name: "a session parameter added", next: answer(func(s string) string { return strings.Replace(s, keyF, keyF+" UNENCRYPTED_SRTCP", 1) })},
		{name: "new key with a session parameter added", next: answer(func(s string) string {
			return strings.Replace(s, keyF, "AFjSIYM01TZteoiVwn6yulRs0CRlE0DFrU+nHmUi UNENCRYPTED_SRTCP", 1)
		})},
		{name: "new key not base64", next: sdesAnswer(dirInactive, "10.0.0.2", "50000", "not*base64*at*all*not*base64*at*all*no")},
		{name: "new key too short", next: sdesAnswer(dirInactive, "10.0.0.2", "50000", "AFjSIYM01TZteoiVwn6yulRs")},
		{name: "new key with a bad MKI", next: sdesAnswer(dirInactive, "10.0.0.2", "50000", "AFjSIYM01TZteoiVwn6yulRs0CRlE0DFrU+nHmUi|1:9")},
		{name: "new suite", next: answer(func(s string) string { return strings.Replace(s, "SHA1_80", "SHA1_32", 1) })},
		{name: "new tag", next: answer(func(s string) string { return strings.Replace(s, "a=crypto:1 ", "a=crypto:2 ", 1) })},
		{name: "new address", next: sdesAnswer(dirInactive, "10.0.0.3", "50000", keyF)},
		{name: "new port", next: sdesAnswer(dirInactive, "10.0.0.2", "50002", keyF)},
		{name: "codec in use dropped", next: desc("v=0", "o=PeerEdge 7 8 IN IP4 10.0.0.2", "s=PeerEdge", "c=IN IP4 10.0.0.2", "t=0 0",
			"m=audio 50000 RTP/SAVP 101", "a=rtpmap:101 telephone-event/8000", "a=fmtp:101 0-15",
			"a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:"+keyF)},
		{name: "other codec added this side does not have", next: desc("v=0", "o=PeerEdge 7 8 IN IP4 10.0.0.2", "s=PeerEdge", "c=IN IP4 10.0.0.2", "t=0 0",
			"m=audio 50000 RTP/SAVP 0 9 101", "a=rtpmap:0 PCMU/8000", "a=rtpmap:9 G722/8000", "a=rtpmap:101 telephone-event/8000",
			"a=fmtp:101 0-15", "a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:"+keyF), same: true, peerOffer: true, peerAnswer: true},
		{name: "codec this side has added", next: answer(func(s string) string {
			return strings.Replace(strings.Replace(s, "RTP/SAVP 0 101", "RTP/SAVP 0 8 101", 1), "a=rtpmap:0 PCMU/8000", "a=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000", 1)
		})},
		{name: "payload type moved", next: answer(func(s string) string {
			return strings.Replace(strings.Replace(s, "RTP/SAVP 0 101", "RTP/SAVP 0 96", 1), "a=rtpmap:101 telephone-event/8000\r\na=fmtp:101 0-15", "a=rtpmap:96 telephone-event/8000\r\na=fmtp:96 0-15", 1)
		})},
		{name: "fmtp changed", next: answer(func(s string) string { return strings.Replace(s, "a=fmtp:101 0-15", "a=fmtp:101 0-11", 1) })},
		{name: "clock rate changed", next: answer(func(s string) string { return strings.Replace(s, "a=rtpmap:0 PCMU/8000", "a=rtpmap:0 PCMU/16000", 1) })},
		{name: "an unused crypto alternative added", next: withLine(sdesAnswer(dirInactive, "10.0.0.2", "50000", keyF),
			"a=crypto:2 AES_CM_128_HMAC_SHA1_32 inline:AFjSIYM01TZteoiVwn6yulRs0CRlE0DFrU+nHmUi"), same: true, peerOffer: true, peerAnswer: true},
		{name: "rtcp-mux added, this side without it", next: withLine(committed, "a=rtcp-mux"), same: true, peerOffer: true, peerAnswer: true},
		{name: "rtcp-mux added, this side muxes", next: withLine(committed, "a=rtcp-mux"), mux: true},
		{name: "answer narrows an offer and re-keys", next: fsHoldAnswer, committed: fsOffer, active: ourAnswer, peerAnswer: true},
		{name: "answer keeps one of two telephone-event rates", next: fsHoldAnswer, committed: fsOfferTwoRates, active: ourAnswer, peerAnswer: true},
		{name: "answer drops the rtcp-mux this side muxes on", next: fsHoldAnswer, committed: fsOffer, active: ourAnswer, mux: true},
		{name: "answer keeps the codec diago sends, not active's first", next: []byte(strings.NewReplacer("RTP/SAVP 0 101", "RTP/SAVP 8 101",
			"a=rtpmap:0 PCMU/8000", "a=rtpmap:8 PCMA/8000").Replace(string(fsHoldAnswer))), committed: fsOffer, active: ourAnswer, inUse: "pcma", peerAnswer: true},
		{name: "answer drops the codec diago sends", next: fsHoldAnswer, committed: fsOffer, active: ourAnswer, inUse: "pcma"},
		{name: "answer keeps only a codec not in use", next: []byte(strings.NewReplacer("RTP/SAVP 0 101", "RTP/SAVP 8 101",
			"a=rtpmap:0 PCMU/8000", "a=rtpmap:8 PCMA/8000").Replace(string(fsHoldAnswer))), committed: fsOffer, active: ourAnswer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, a := committed, sdesOffer("")
			if tc.committed != nil {
				c = tc.committed
			}
			if tc.active != nil {
				a = tc.active
			}
			inUse := tc.inUse
			if inUse == "" {
				inUse = "pcmu"
			}
			assert.Equal(t, tc.same, sameMedia(tc.next, c, a, tc.mux), "sameMedia")
			assert.Equal(t, tc.peerOffer, peerContinues(tc.next, c, a, inUse, tc.mux, false), "peer offer")
			assert.Equal(t, tc.peerAnswer, peerContinues(tc.next, c, a, inUse, tc.mux, true), "peer answer")
		})
	}
}

func TestKeptRender(t *testing.T) {
	t.Parallel()

	o := &mediaOwner{active: sdesOffer(""), committed: sdesAnswer("", "10.0.0.2", "50000", keyF)}
	held := string(o.keptRender(dirInactive))
	assert.Contains(t, held, keyA, "the key is the one in use")
	assert.Contains(t, held, "m=audio 40000 RTP/SAVP 0 101\r\n", "narrowed to what was negotiated")
	assert.NotContains(t, held, "PCMA")
	assert.Contains(t, held, "a=inactive")
	assert.Equal(t, dirInactive, sdp.Direction([]byte(held)))

	resumed := o.keptRender(dirSendrecv)
	assert.Equal(t, dirSendrecv, sdp.Direction(resumed))
	assert.NotContains(t, string(resumed), "a=inactive")
}

func TestStampOrigin(t *testing.T) {
	t.Parallel()

	o := &mediaOwner{}
	origin := func(b []byte) string {
		for l := range strings.SplitSeq(string(b), "\r\n") {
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
	t.Parallel()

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
	t.Parallel()

	// diago took the offerer's session ID 7 from RemoteSDP before rendering.
	o := &mediaOwner{committed: sdesAnswer("", "10.0.0.2", "50000", keyF)}
	answer := []byte(strings.Replace(string(sdesOffer("")), "o=- 100 100", "o=- 7 8", 1))
	first, ok := sdp.ParseOrigin(o.stampOrigin(answer))
	require.True(t, ok)
	assert.NotEqual(t, uint64(7), first.ID, "the answer's origin is not the offerer's")
	next, _ := sdp.ParseOrigin(o.stampOrigin(answer))
	assert.Equal(t, first.ID, next.ID, "and stays the call's")
}

func TestNextROC(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		roc       uint32
		last, seq uint16
		want      uint32
	}{
		{0, 10, 11, 0},
		{1, 65535, 0, 2},
		{1, 65000, 100, 2},
		{1, 40000, 39000, 1},
		{2, 5, 65530, 1},
		{0, 5, 65530, 0},
		{1, 100, 30000, 1},
	} {
		assert.Equal(t, tc.want, nextROC(tc.roc, tc.last, tc.seq), "roc %d last %d seq %d", tc.roc, tc.last, tc.seq)
	}
}
