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

	"github.com/46labs/sipmaid/pkg/types"
)

var testKey = []byte("0123456789abcdef0123456789abcd") // 16-byte key, 14-byte salt

func sdesAudio(keyParams string) []byte {
	return []byte("v=0\r\nm=audio 4000 RTP/SAVP 0\r\n" +
		"a=crypto:1 AES_CM_128_HMAC_SHA1_32 inline:" + base64.StdEncoding.EncodeToString(testKey[:30]) + "\r\n" +
		"a=crypto:2 AES_CM_128_HMAC_SHA1_80 inline:" + keyParams + "\r\n")
}

func TestSDESContext(t *testing.T) {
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

	send(testRTP, p) // before a key: not counted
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
	want := struct{ RTPOK, RTPBad, RTCPOK, RTCPBad int64 }{1, 2, 1, 2}
	require.Eventually(t, func() bool {
		c := m.srtpCounts()
		return c.RTPOK == want.RTPOK && c.RTPBad == want.RTPBad && c.RTCPOK == want.RTCPOK && c.RTCPBad == want.RTCPBad
	}, 2*time.Second, 5*time.Millisecond, "counts %+v", m.srtpCounts())
}

// TestSDESContextMKI: a key with an MKI authenticates packets carrying it.
func TestSDESContextMKI(t *testing.T) {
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
	for _, srtpMode := range []string{"", "sdes"} {
		port := strings.TrimPrefix(freeUDPPort(t), "127.0.0.1:")
		d := NewDiago("UAC")
		err := d.Start(context.Background(), types.Participant{Name: "UAC", Bind: "localhost:" + port, Transport: "udp", SRTP: srtpMode})
		_ = d.Stop()
		require.Error(t, err, "srtp=%q", srtpMode)
		assert.Contains(t, err.Error(), "local addr must be set", "srtp=%q", srtpMode)
	}
}
