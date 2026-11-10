package endpoint

import (
	"context"
	"encoding/base64"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
	"github.com/pion/srtp/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/types"
)

var testKey = []byte("0123456789abcdef0123456789abcd") // 16-byte key, 14-byte salt

func sdesAudio(keyParams string) []byte {
	return []byte("v=0\r\nm=audio 4000 RTP/SAVP 0\r\n" +
		"a=crypto:1 AES_CM_128_HMAC_SHA1_32 inline:" + base64.StdEncoding.EncodeToString(testKey[:30]) + "\r\n" +
		"a=crypto:2 AES_CM_128_HMAC_SHA1_80 inline:" + keyParams + "\r\n")
}

func TestSDESContext(t *testing.T) {
	t.Parallel()

	key := base64.StdEncoding.EncodeToString(testKey)
	p80 := srtp.ProtectionProfileAes128CmHmacSha1_80
	for _, tt := range []struct {
		name   string
		params string
		ok     bool
	}{
		{"plain key", key, true},
		{"lifetime", key + "|2^31", true},
		{"lifetime and MKI", key + "|2^31|1:1", true},
		{"MKI only", key + "|1:4", true},
		{"bad MKI length", key + "|1:9", false},
		{"bad MKI value", key + "|x:1", false},
		{"bad base64", "!!!", false},
		{"short key", base64.StdEncoding.EncodeToString(testKey[:20]), false},
	} {
		got := sdesContext(sdesAudio(tt.params), p80)
		assert.Equal(t, tt.ok, got != nil, tt.name)
	}
	assert.Nil(t, sdesContext([]byte("v=0\r\nm=audio 4000 RTP/AVP 0\r\n"), p80), "no crypto line")
	assert.Nil(t, sdesContext(sdesAudio(key), srtp.ProtectionProfileAeadAes128Gcm), "no line of that suite")
}

// TestSDESKeysForDiago: diago fails a key carrying a lifetime; the
// normalized description is one it accepts.
func TestSDESKeysForDiago(t *testing.T) {
	t.Parallel()

	key := base64.StdEncoding.EncodeToString(testKey)
	in := sdesAudio(key + "|2^31|1:1")
	out := sdesKeysForDiago(in)
	assert.Contains(t, string(out), "a=crypto:2 AES_CM_128_HMAC_SHA1_80 inline:"+key+"|1:1\r\n", "the MKI stays")
	assert.NotContains(t, string(out), "2^31")
	in = sdesAudio(key + "|2^31")
	out = sdesKeysForDiago(in)
	assert.Contains(t, string(out), "a=crypto:2 AES_CM_128_HMAC_SHA1_80 inline:"+key+"\r\n")

	sess := func() *media.MediaSession {
		ms, err := media.NewMediaSession(net.IPv4(127, 0, 0, 1), 0)
		require.NoError(t, err)
		t.Cleanup(func() { _ = ms.Close() })
		ms.SecureRTP, ms.SRTPAlg = 1, uint16(srtp.ProtectionProfileAes128CmHmacSha1_80)
		return ms
	}
	offer := append([]byte("o=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n"), in[len("v=0\r\n"):]...)
	offer = append([]byte("v=0\r\n"), offer...)
	assert.Error(t, sess().RemoteSDP(offer), "diago rejects inline:KEY|lifetime")
	assert.NoError(t, remoteSDP(sess(), offer))
}

// TestRTPTransportVerifiesSRTP: inbound RTP and RTCP count as authenticated
// under the committed remote key, plaintext and other keys as not.
func TestRTPTransportVerifiesSRTP(t *testing.T) {
	t.Parallel()

	m, err := newRTPTransport(net.IPv4(127, 0, 0, 1), transportConfig{profile: srtp.ProtectionProfileAes128CmHmacSha1_80})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.pair.Close() })
	p := m.rtp.LocalAddr().(*net.UDPAddr).Port
	peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = peer.Close() })
	send := func(b []byte, port int) {
		_, err := peer.WriteTo(b, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		require.NoError(t, err)
	}
	encrypt := func(key []byte) (rtpPkt, rtcpPkt []byte) {
		ctx, err := srtp.CreateContext(key[:16], key[16:30], srtp.ProtectionProfileAes128CmHmacSha1_80)
		require.NoError(t, err)
		raw, err := (&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 1, SSRC: 1}, Payload: []byte{1, 2, 3}}).Marshal()
		require.NoError(t, err)
		rtpPkt, err = ctx.EncryptRTP(nil, raw, nil)
		require.NoError(t, err)
		rtcpPkt, err = ctx.EncryptRTCP(nil, testRTCP, nil)
		require.NoError(t, err)
		return rtpPkt, rtcpPkt
	}

	send(testRTP, p) // before a key: not counted as SRTP, counted as RTP
	readFrom(t, m.pair.RTP())
	m.follow(sdesAudio(base64.StdEncoding.EncodeToString(testKey)))

	goodRTP, goodRTCP := encrypt(testKey)
	other := append([]byte("ffffffffffffffff"), testKey[16:]...)
	badRTP, badRTCP := encrypt(other)
	send(goodRTP, p)
	send(goodRTCP, p+1)
	send(testRTP, p)
	send(badRTP, p)
	send(testRTCP, p+1)
	send(badRTCP, p+1)
	want := mediapkg.SRTPCounts{RTPOK: 1, RTPBad: 2, RTCPOK: 1, RTCPBad: 2, RTP: 4}
	require.Eventually(t, func() bool {
		return m.srtpCounts() == want
	}, 2*time.Second, 5*time.Millisecond, "counts %+v", m.srtpCounts())
}

// TestSDESContextMKI: a key with an MKI authenticates packets carrying it.
func TestSDESContextMKI(t *testing.T) {
	t.Parallel()

	ctx := sdesContext(sdesAudio(base64.StdEncoding.EncodeToString(testKey)+"|2^31|5:2"), srtp.ProtectionProfileAes128CmHmacSha1_80)
	require.NotNil(t, ctx)
	sender, err := srtp.CreateContext(testKey[:16], testKey[16:30], srtp.ProtectionProfileAes128CmHmacSha1_80, srtp.MasterKeyIndicator([]byte{0, 5}))
	require.NoError(t, err)
	raw, err := (&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 1, SSRC: 1}, Payload: []byte{1}}).Marshal()
	require.NoError(t, err)
	enc, err := sender.EncryptRTP(nil, raw, nil)
	require.NoError(t, err)
	_, err = ctx.DecryptRTP(nil, enc, nil)
	assert.NoError(t, err)
}

// TestSDESHostnameBindRejected: a hostname bind has no IP for the RTP
// socket; an srtp=sdes participant is refused as a plain one is, rather
// than binding the wildcard.
func TestSDESHostnameBindRejected(t *testing.T) {
	t.Parallel()

	for _, srtpMode := range []string{"", "sdes"} {
		port := strings.TrimPrefix(freeUDPPort(t), "127.0.0.1:")
		d := NewDiago("UAC")
		err := d.Start(context.Background(), types.Participant{Name: "UAC", Bind: "localhost:" + port, Transport: "udp", SRTP: srtpMode})
		_ = d.Stop()
		require.Error(t, err, "srtp=%q", srtpMode)
		assert.Contains(t, err.Error(), "local addr must be set", "srtp=%q", srtpMode)
	}
}

// TestRTPTransportFollowsPeerKey: a peer that changes its key in a kept-key
// exchange is checked under the new key, and what it sends reaches diago
// under the key diago holds, with the rollover counter diago's context
// reached; datagrams still under the old key are dropped.
func TestRTPTransportFollowsPeerKey(t *testing.T) {
	t.Parallel()

	p80 := srtp.ProtectionProfileAes128CmHmacSha1_80
	m, err := newRTPTransport(net.IPv4(127, 0, 0, 1), transportConfig{profile: p80})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.pair.Close() })
	port := m.rtp.LocalAddr().(*net.UDPAddr).Port
	peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = peer.Close() })
	send := func(b []byte, port int) {
		_, err := peer.WriteTo(b, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		require.NoError(t, err)
	}
	keyB := append([]byte("ffffffffffffffff"), testKey[16:]...)
	sdesLine := func(key []byte) sdp.Crypto {
		return sdp.Crypto{Tag: "2", Suite: "AES_CM_128_HMAC_SHA1_80", Key: base64.StdEncoding.EncodeToString(key)}
	}
	ctxFor := func(key []byte) *srtp.Context {
		ctx, err := srtp.CreateContext(key[:16], key[16:30], p80)
		require.NoError(t, err)
		return ctx
	}
	sendA, sendB, diagoA := ctxFor(testKey), ctxFor(keyB), ctxFor(testKey)
	rtpUnder := func(ctx *srtp.Context, seq uint16) []byte {
		raw, err := (&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: seq, SSRC: 1}, Payload: []byte{byte(seq)}}).Marshal()
		require.NoError(t, err)
		enc, err := ctx.EncryptRTP(nil, raw, nil)
		require.NoError(t, err)
		return enc
	}
	rtcpUnder := func(ctx *srtp.Context) []byte {
		enc, err := ctx.EncryptRTCP(nil, testRTCP, nil)
		require.NoError(t, err)
		return enc
	}
	diagoReads := func(seq uint16) {
		t.Helper()
		got, _ := readFrom(t, m.pair.RTP())
		var h rtp.Header
		_, err := diagoA.DecryptRTP(nil, got, &h)
		require.NoError(t, err, "diago decrypts under the key it holds")
		require.Equal(t, seq, h.SequenceNumber)
	}

	m.follow(sdesAudio(base64.StdEncoding.EncodeToString(testKey)))
	// The peer's stream wraps under the first key: diago's ROC is 1. The
	// new key starts at the next wrap, so diago infers ROC 2 for it.
	for _, seq := range []uint16{65535, 0, 30000, 60000, 65535} {
		send(rtpUnder(sendA, seq), port)
		diagoReads(seq)
	}

	// Two SRTCP reports under the first key: indexes 1 and 2.
	for range 2 {
		send(rtcpUnder(sendA), port+1)
		readFrom(t, m.pair.RTCP())
	}

	// The new key starts a new context, as a fork's does (follow).
	m.negotiate(sdesLine(keyB))
	send(rtpUnder(sendA, 1), port) // still the old key: dropped
	send(rtpUnder(sendB, 0), port)
	diagoReads(0)
	send(rtpUnder(sendB, 2), port)
	diagoReads(2)

	send(rtcpUnder(sendA), port+1) // dropped
	send(rtcpUnder(sendB), port+1)
	got, _ := readFrom(t, m.pair.RTCP())
	plain, err := diagoA.DecryptRTCP(nil, got, nil)
	require.NoError(t, err)
	require.Equal(t, testRTCP, plain)
	_, index, ok := srtcpIndex(got, p80, 0)
	require.True(t, ok)
	require.Equal(t, uint32(3), index, "the re-encrypted report does not reuse an index under diago's key")
	for range 2 { // indexes 4 and 5 under diago's key
		send(rtcpUnder(sendB), port+1)
		readFrom(t, m.pair.RTCP())
	}
	require.Eventually(t, func() bool {
		c := m.srtpCounts()
		return c.RTPOK == 7 && c.RTPBad == 1 && c.RTCPOK == 5 && c.RTCPBad == 1
	}, 2*time.Second, 5*time.Millisecond, "counts %+v", m.srtpCounts())

	// The same key again, or with a lifetime, changes nothing; the peer back
	// on diago's key stays re-encrypted; diago taking a new session stops it.
	reencrypts := func() bool {
		m.verifyMu.Lock()
		defer m.verifyMu.Unlock()
		return m.out != nil
	}
	verifier := func() *srtp.Context {
		m.verifyMu.Lock()
		defer m.verifyMu.Unlock()
		return m.verify
	}
	before := verifier()
	m.negotiate(sdesLine(keyB))
	withLifetime := sdesLine(keyB)
	withLifetime.Lifetime = "2^31"
	m.negotiate(withLifetime)
	require.Same(t, before, verifier(), "the checker keeps its context and its rollover counter")
	send(rtpUnder(sendB, 3), port)
	diagoReads(3)
	require.True(t, reencrypts())
	// The peer back on its first context: diago's key, at the rollover
	// counter the re-encrypted packets took it to. Its next SRTCP index, 4,
	// is one diago already took from a re-encrypted report.
	// A forged first packet whose sequence number picks the wrong rollover
	// counter is dropped and leaves the checker as it was.
	m.negotiate(sdesLine(testKey))
	require.True(t, reencrypts())
	forger := ctxFor(append([]byte("eeeeeeeeeeeeeeee"), testKey[16:]...))
	send(rtpUnder(forger, 40000), port)
	send(rtpUnder(sendA, 4), port)
	diagoReads(4)
	send(rtcpUnder(sendA), port+1)
	got, _ = readFrom(t, m.pair.RTCP())
	_, index, _ = srtcpIndex(got, p80, 0)
	require.Equal(t, uint32(6), index, "past the index diago reached")
	_, err = diagoA.DecryptRTCP(nil, got, nil)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		c := m.srtpCounts()
		return c.RTPOK == 9 && c.RTPBad == 2 && c.RTCPOK == 6
	}, 2*time.Second, 5*time.Millisecond, "counts %+v", m.srtpCounts())
	m.follow(sdesAudio(base64.StdEncoding.EncodeToString(keyB)))
	require.False(t, reencrypts())
}

// TestHeldKey: the highest index per SSRC ignores late packets, and a
// fresh context is seeded from it once.
func TestHeldKey(t *testing.T) {
	t.Parallel()

	k := newHeldKey("KEY|2^31|1:2")
	assert.Equal(t, 2, k.mkiLen)
	for _, seq := range []uint16{65000, 65535, 10, 65530, 5} {
		k.sawRTP(7, seq)
	}
	assert.Equal(t, uint64(1<<16|10), k.rtp[7], "ROC 1, sequence 10; the late packets do not count")

	ctx, err := srtp.CreateContext(testKey[:16], testKey[16:30], srtp.ProtectionProfileAes128CmHmacSha1_80)
	require.NoError(t, err)
	k.seedRTP(ctx, 7, 11)
	roc, ok := ctx.ROC(7)
	require.True(t, ok)
	assert.Equal(t, uint32(1), roc)
	k.seedRTP(ctx, 9, 11)
	_, ok = ctx.ROC(9)
	assert.False(t, ok, "an SSRC never seen is not seeded")

	k.sawRTCP(7, 4)
	k.sawRTCP(7, 2)
	k.seedRTCP(ctx, 7)
	index, ok := ctx.Index(7)
	require.True(t, ok)
	assert.Equal(t, uint32(4), index)
	k.sawRTCP(7, 9)
	k.seedRTCP(ctx, 7)
	index, _ = ctx.Index(7)
	assert.Equal(t, uint32(4), index, "a context already on the SSRC keeps its own index")
	assert.Equal(t, 0, sdesMKILen("KEY|2^31"))
}
