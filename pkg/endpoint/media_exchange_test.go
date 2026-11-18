package endpoint

import (
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/require"

	sipaudio "github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/dialog"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/types"
)

// armedCall returns a call with RTP armed against a loopback peer media
// session, and that peer.
func armedCall(t *testing.T) (*Diago, *call, *media.MediaSession) {
	t.Helper()
	return armedCallWith(t, nil)
}

// armedCallWith is armedCall with the peer offering only peerCodecs (nil:
// diago's defaults), so the local session keeps only those after the answer.
func armedCallWith(t *testing.T, peerCodecs []media.Codec) (*Diago, *call, *media.MediaSession) {
	t.Helper()
	local, err := media.NewMediaSession(net.IPv4(127, 0, 0, 1), 0)
	require.NoError(t, err)
	peer, err := media.NewMediaSession(net.IPv4(127, 0, 0, 1), 0)
	require.NoError(t, err)
	if peerCodecs != nil {
		peer.Codecs = peerCodecs
	}
	t.Cleanup(func() { _ = peer.Close() })
	require.NoError(t, peer.RemoteSDP(local.LocalSDP()))
	require.NoError(t, local.RemoteSDP(peer.LocalSDP()))

	d := NewDiago("UA")
	c := newCall()
	c.setMediaSession(local)
	d.initRTP(c)
	require.NotNil(t, c.media.load().rtp, "RTP armed")
	t.Cleanup(c.closeMedia)
	return d, c, peer
}

// offer runs buildForkOffer for a re-INVITE with step's @sdp edits.
func offer(t *testing.T, d *Diago, c *call, ds *dialog.State, cseq uint32, cfg *types.SDPConfig) []byte {
	t.Helper()
	wire, _, err := d.buildForkOffer(c, types.Step{SDP: cfg}, ds, cseq, dialog.RoleUAC, false)
	require.NoError(t, err)
	return wire
}

var onlyPCMA = &types.SDPConfig{Codecs: []string{"PCMA"}}

func pending(c *call) *exchange {
	var x *exchange
	c.media.do(func() { x = c.media.pending })
	return x
}

func TestOutboundExchange(t *testing.T) {
	t.Parallel()

	ds := dialog.NewState("d")

	t.Run("a 2xx answer commits", func(t *testing.T) {
		d, c, peer := armedCall(t)
		before := c.media.load()
		wire := offer(t, d, c, ds, 2, onlyPCMA)
		require.NotNil(t, pending(c), "a @sdp.codec narrowing stays forkable")

		answerer := peer.Fork()
		require.NoError(t, answerer.RemoteSDP(wire))
		d.commitOnAnswer(c, ds, 2, dialog.RoleUAC, answerer.LocalSDP())

		after := c.media.load()
		require.Nil(t, pending(c))
		require.NotSame(t, before.sess, after.sess)
		require.NotSame(t, before.rtp, after.rtp)
		require.Same(t, before.path, after.path, "consumers keep their path")
		require.Equal(t, "PCMA", media.CodecAudioFromSession(after.sess).Name)
		require.NotSame(t, before.writer, after.writer, "a codec change publishes a new writer")
		require.Same(t, before.reader, after.reader)
		require.NoError(t, after.err)

		// The narrowing was for that offer only: PCMU can be offered again.
		back := offer(t, d, c, ds, 3, &types.SDPConfig{Codecs: []string{"PCMU"}})
		require.Contains(t, string(back), "RTP/AVP 0")
		require.NotNil(t, pending(c))
	})

	t.Run("a codec the last answer dropped can still be offered", func(t *testing.T) {
		d, c, _ := armedCallWith(t, []media.Codec{media.CodecAudioUlaw})
		require.Equal(t, "PCMU", media.CodecAudioFromSession(c.mediaSession()).Name)
		wire := offer(t, d, c, ds, 2, onlyPCMA)
		require.Contains(t, string(wire), "RTP/AVP 8", "the fork offers from the configured codecs")
		require.NotNil(t, pending(c))
	})

	t.Run("a non-2xx drops", func(t *testing.T) {
		d, c, _ := armedCall(t)
		before := c.media.load()
		offer(t, d, c, ds, 2, nil)
		require.NotNil(t, pending(c))
		d.dropExchange(c, ds, 2, dialog.RoleUAC)
		require.Nil(t, pending(c))
		require.Same(t, before, c.media.load(), "media continues unchanged")
	})

	t.Run("an answer the fork refuses drops", func(t *testing.T) {
		d, c, _ := armedCall(t)
		before := c.media.load()
		offer(t, d, c, ds, 2, onlyPCMA)
		d.commitOnAnswer(c, ds, 2, dialog.RoleUAC, []byte("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 18\r\n"))
		require.Nil(t, pending(c))
		require.Same(t, before, c.media.load())
	})

	t.Run("a second re-INVITE gets no fork", func(t *testing.T) {
		d, c, _ := armedCall(t)
		offer(t, d, c, ds, 2, nil)
		offer(t, d, c, ds, 3, nil)
		require.Equal(t, uint32(2), pending(c).cseq)
	})

	t.Run("a direction edit forks rendering that direction", func(t *testing.T) {
		d, c, _ := armedCall(t)
		wire := offer(t, d, c, ds, 2, &types.SDPConfig{Direction: "sendonly"})
		x := pending(c)
		require.NotNil(t, x, "a hold re-INVITE reaches media")
		require.Equal(t, "sendonly", x.fork.Mode)
		require.Contains(t, string(wire), "a=sendonly")
	})

	t.Run("a wire the fork would not produce gets no fork", func(t *testing.T) {
		d, c, _ := armedCall(t)
		offer(t, d, c, ds, 2, &types.SDPConfig{Codecs: []string{"G729"}})
		require.Nil(t, pending(c), "a codec the fork does not have")
	})

	t.Run("an SDES call forks and keeps SDES", func(t *testing.T) {
		d, c, _ := armedCall(t)
		c.media.do(func() {
			c.media.load().sess.SecureRTP, c.media.load().sess.SRTPAlg = 1, media.SRTPProfileAes128CmHmacSha1_80
		})
		wire := offer(t, d, c, ds, 2, &types.SDPConfig{Direction: "inactive"})
		x := pending(c)
		require.NotNil(t, x)
		require.Equal(t, 1, x.fork.SecureRTP)
		require.Contains(t, string(wire), "a=crypto:")
		require.Contains(t, string(wire), "a=inactive")
	})

	t.Run("an SDES suite change gets no fork", func(t *testing.T) {
		d, c, _ := armedCall(t)
		c.media.do(func() {
			c.media.load().sess.SecureRTP, c.media.load().sess.SRTPAlg = 1, media.SRTPProfileAes128CmHmacSha1_80
		})
		offer(t, d, c, ds, 2, &types.SDPConfig{Crypto: "AES_CM_128_HMAC_SHA1_32"})
		require.Nil(t, pending(c), "the fork keys with the session's suite, not the wire's")
	})

	t.Run("a DTLS call gets no fork", func(t *testing.T) {
		d, c, _ := armedCall(t)
		c.media.do(func() { c.media.load().sess.SecureRTP = 2 })
		offer(t, d, c, ds, 2, nil)
		require.Nil(t, pending(c))
	})
}

func TestInboundExchange(t *testing.T) {
	t.Parallel()

	ds := dialog.NewState("d")

	t.Run("the 2xx answers from the fork and commits once sent", func(t *testing.T) {
		d, c, peer := armedCall(t)
		before := c.media.load()
		offer := applySDP(peer.Fork().LocalSDP(), &types.SDPConfig{Codecs: []string{"PCMA"}})
		d.noteInboundSDP(c, ds, offer, false)
		d.openAnswerExchange(c, ds, 5, dialog.RoleUAS, offer, false)
		require.NotNil(t, pending(c))

		answer, fromFork, err := d.buildLocalSDPFor(c, types.Step{}, SDPRoleAnswer, ds, ds, 5, dialog.RoleUAS)
		require.NoError(t, err)
		require.True(t, fromFork)
		require.Contains(t, string(answer), "RTP/AVP 8", "the answer takes the offer's codec")
		require.Same(t, before, c.media.load(), "nothing switches before the answer is sent")

		d.commitAnswerSent(c, ds, 5, dialog.RoleUAS)
		require.Equal(t, "PCMA", media.CodecAudioFromSession(c.media.load().sess).Name)
	})

	t.Run("@sdp.codec on the 2xx narrows the fork", func(t *testing.T) {
		d, c, peer := armedCall(t)
		offer := peer.Fork().LocalSDP() // PCMU and PCMA
		d.noteInboundSDP(c, ds, offer, false)
		d.openAnswerExchange(c, ds, 5, dialog.RoleUAS, offer, false)
		answer, fromFork, err := d.buildLocalSDPFor(c, types.Step{SDP: onlyPCMA}, SDPRoleAnswer, ds, ds, 5, dialog.RoleUAS)
		require.NoError(t, err)
		require.True(t, fromFork, "a codec narrowing keeps the update")
		require.Contains(t, string(answer), "RTP/AVP 8")
		require.NotContains(t, string(answer), "RTP/AVP 0")
		d.commitAnswerSent(c, ds, 5, dialog.RoleUAS)
		require.Equal(t, "PCMA", media.CodecAudioFromSession(c.media.load().sess).Name)
	})

	t.Run("an @sdp edit on the 2xx drops the fork", func(t *testing.T) {
		d, c, peer := armedCall(t)
		before := c.media.load()
		offer := peer.Fork().LocalSDP()
		d.noteInboundSDP(c, ds, offer, false)
		d.openAnswerExchange(c, ds, 5, dialog.RoleUAS, offer, false)
		_, fromFork, err := d.buildLocalSDPFor(c, types.Step{SDP: &types.SDPConfig{Direction: "recvonly"}}, SDPRoleAnswer, ds, ds, 5, dialog.RoleUAS)
		require.NoError(t, err)
		require.False(t, fromFork)
		require.Nil(t, pending(c))
		require.Same(t, before, c.media.load())
	})

	t.Run("an offer the fork refuses opens nothing", func(t *testing.T) {
		d, c, _ := armedCall(t)
		d.openAnswerExchange(c, ds, 5, dialog.RoleUAS, []byte("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 18\r\n"), false)
		require.Nil(t, pending(c))
	})
}

// A monitor that fails to restart leaves RTP on the new session and fails
// the next media step instead of claiming the old one still runs.
func TestSwitchMediaRecordsMonitorFailure(t *testing.T) {
	t.Parallel()

	d, c, peer := armedCall(t)
	ds := dialog.NewState("d")
	wire := offer(t, d, c, ds, 2, nil)
	// Closed sockets fail both MonitorClose and the new monitor's start.
	require.NoError(t, c.mediaSession().Close())

	answerer := peer.Fork()
	require.NoError(t, answerer.RemoteSDP(wire))
	d.commitOnAnswer(c, ds, 2, dialog.RoleUAC, answerer.LocalSDP())

	v := c.media.load()
	require.Error(t, v.err)
	require.Error(t, d.playAudio(t.Context(), c, "../../audio/reference.wav", sipaudio.Playback{}), "the next media step reports it")
	require.Error(t, d.awaitWebRTC(t.Context(), c), "so does AwaitMedia, which every media step runs first")
}

func TestOfferedCodecsAndSameAudio(t *testing.T) {
	t.Parallel()

	sess, err := media.NewMediaSession(net.IPv4(127, 0, 0, 1), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close() })
	full := sess.LocalSDP()

	narrowed := applySDP(full, &types.SDPConfig{Codecs: []string{"PCMA"}})
	got := offeredCodecs(sess.Codecs, narrowed)
	require.Len(t, got, 1)
	require.Equal(t, "PCMA", got[0].Name)

	require.True(t, sameAudio(full, full))
	reorigin := strings.Replace(string(full), "o=", "o=x", 1)
	require.True(t, sameAudio(full, []byte(reorigin)), "o= is ignored")
	require.False(t, sameAudio(full, narrowed))
	require.False(t, sameAudio(full, applySDP(full, &types.SDPConfig{Direction: "sendonly"})))
	_, sections := sdp.Split(full)
	require.NotEmpty(t, sections)
}

type countingWriter struct{ n int }

func (w *countingWriter) WriteRTP(*rtp.Packet) error { w.n++; return nil }

// After a switch that retired PCMU, a frame a writer still sends as PCMU is
// dropped; PCMA and other payload types (telephone-event) pass.
func TestRTPPathDropsRetiredCodec(t *testing.T) {
	t.Parallel()

	_, c, _ := armedCall(t)
	p := c.media.load().path
	obs := &writeCounter{}
	p.setObserver(obs)
	p.setRTP(c.media.load().rtp, 0)

	require.NoError(t, p.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 0}}))
	require.Equal(t, 0, obs.n, "the retired codec's frame is not sent")
	_ = p.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 8}})
	_ = p.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 101}})
	require.Equal(t, 2, obs.n)
}

type writeCounter struct{ n int }

func (w *writeCounter) OnRTPRead(*rtp.Packet, time.Time)  {}
func (w *writeCounter) OnRTPWrite(*rtp.Packet, time.Time) { w.n++ }

// Opus is not re-encoded: a re-INVITE that moves the call off it ends the
// playback with an error instead of sending Opus under another label.
func TestOpusPlaybackStopsOnCodecChange(t *testing.T) {
	t.Parallel()

	w := media.NewRTPPacketWriter(&countingWriter{}, media.CodecAudioOpus)
	calls := 0
	current := func() uint8 {
		calls++
		if calls > 2 {
			return 0
		}
		return media.CodecAudioOpus.PayloadType
	}
	_, err := playOpusToRTP(t.Context(), time.Now(), "../../audio/tone-1khz.opus", 1, w, media.CodecAudioOpus.PayloadType, current)
	require.ErrorContains(t, err, "codec changed mid-playback")
}

// A rejected fork offer still spent its o= version: the running session's
// next offer must carry a newer one.
func TestRejectedOfferKeepsVersionMonotonic(t *testing.T) {
	t.Parallel()

	d, c, _ := armedCall(t)
	ds := dialog.NewState("d")
	version := func(body []byte) string {
		for l := range strings.SplitSeq(string(body), "\r\n") {
			if f := strings.Fields(l); len(f) > 2 && strings.HasPrefix(l, "o=") {
				return f[2]
			}
		}
		return ""
	}
	rejected := version(offer(t, d, c, ds, 2, onlyPCMA))
	d.dropExchange(c, ds, 2, dialog.RoleUAC)
	next := version(offer(t, d, c, ds, 3, &types.SDPConfig{Direction: "sendonly"})) // from the running session
	r, _ := strconv.ParseUint(rejected, 10, 64)
	n, _ := strconv.ParseUint(next, 10, 64)
	require.Greater(t, n, r, "o= version %s after a rejected %s", next, rejected)
}

// TestExchangeKeyedByDirection: CSeq numbers are per direction, so an ACK
// for our INVITE 5 is not about the peer's INVITE 5. The ACK side's
// answer, drop and commit leave the received re-INVITE's exchange open.
func TestExchangeKeyedByDirection(t *testing.T) {
	t.Parallel()

	ds := dialog.NewState("d")
	d, c, peer := armedCall(t)
	before := c.media.load()
	offer := applySDP(peer.Fork().LocalSDP(), onlyPCMA)
	d.openAnswerExchange(c, ds, 5, dialog.RoleUAS, offer, false)

	var fromFork bool
	c.media.do(func() { _, fromFork = answerExchange(c, ds, 5, dialog.RoleUAC, "") })
	require.False(t, fromFork)
	d.commitAnswerSent(c, ds, 5, dialog.RoleUAC)
	d.dropExchange(c, ds, 5, dialog.RoleUAC)
	require.Same(t, before, c.media.load())
	require.NotNil(t, pending(c), "the peer's re-INVITE keeps its exchange")

	d.commitAnswerSent(c, ds, 5, dialog.RoleUAS)
	require.Equal(t, "PCMA", media.CodecAudioFromSession(c.media.load().sess).Name)
}

// TestCommittedCodecsIncludePeerTelephoneEvent: a peer's remapped
// telephone-event type, which sipmaid sends DTMF on, is reported with the
// committed codecs though it is not common.
func TestCommittedCodecsIncludePeerTelephoneEvent(t *testing.T) {
	t.Parallel()

	_, c, _ := armedCall(t)
	c.media.do(func() {
		addPeerTelephoneEvent(c.media.load().sess, []byte("m=audio 4000 RTP/AVP 0 126\r\na=rtpmap:126 telephone-event/8000\r\n"))
	})
	require.Contains(t, c.committedCodecs(), mediapkg.CodecPT{Name: "telephone-event", PayloadType: 126})
}
