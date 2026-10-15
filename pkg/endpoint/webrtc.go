package endpoint

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"

	"github.com/emiago/diago/media"

	"github.com/46labs/sipmaid/pkg/webrtc"
)

// WebRTCState is what the media property assertions read for a
// `media=webrtc` endpoint: ICE connection state, whether the DTLS-SRTP
// handshake completed, and the first error on the way there.
type WebRTCState struct {
	ICE       string
	Connected bool
	DTLSDone  bool
	Err       error
}

// webrtcLeg is a call's WebRTC media state beside its diago MediaSession.
type webrtcLeg struct {
	transport *webrtc.Transport

	mu       sync.Mutex
	started  bool
	dtlsDone bool
	err      error

	// done closes once the leg is settled: RTP armed after the handshake,
	// or failed. PlayAudio and RecordAudio wait on it, because a media step
	// starts right after the ACK while ICE and DTLS are still running.
	done     chan struct{}
	doneOnce sync.Once
}

func (l *webrtcLeg) fail(err error) {
	l.mu.Lock()
	if l.err == nil {
		l.err = err
	}
	l.mu.Unlock()
	l.settle()
}

func (l *webrtcLeg) settle() { l.doneOnce.Do(func() { close(l.done) }) }

// await blocks until the leg is settled or ctx ends, and returns the leg's
// error if it failed.
func (l *webrtcLeg) await(ctx context.Context) error {
	select {
	case <-l.done:
	case <-ctx.Done():
		return fmt.Errorf("webrtc: %w (ICE %s)", ctx.Err(), l.transport.State())
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

func (l *webrtcLeg) handshakeDone() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.dtlsDone
}

// isStarted reports whether a remote description was already applied. A
// later SDP on the same call (a 200 after a 183 with SDP) must not reach
// RemoteSDP: it would replace the DTLS conn and the finalizer under the
// handshake goroutine (media_session.go:587-606, Finalize :686-692).
func (l *webrtcLeg) isStarted() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.started
}

// newWebRTCMediaSession builds a MediaSession whose sockets are the ICE
// transport's demuxed conns, with DTLS-SRTP and a self-signed certificate.
// diago opens nothing of its own: InitWithListeners replaces Init.
func (d *Diago) newWebRTCMediaSession(bindIP, advertiseIP net.IP) (*media.MediaSession, *webrtcLeg, error) {
	tr, err := webrtc.New(bindIP, advertiseIP)
	if err != nil {
		return nil, nil, err
	}
	cert, err := generateSelfSignedCert(d.advHost)
	if err != nil {
		_ = tr.Close()
		return nil, nil, fmt.Errorf("generate DTLS certificate: %w", err)
	}
	sess := &media.MediaSession{
		Codecs: []media.Codec{media.CodecAudioUlaw, media.CodecAudioAlaw, media.CodecTelephoneEvent8000},
		Mode:   "sendrecv",
	}
	// InitWithListeners forces Mode to sendrecv and derives Laddr from the
	// RTCP conn, which reports the ICE socket; the remote address is set by
	// RemoteSDP later.
	sess.InitWithListeners(tr.RTP(), tr.RTCP(), &net.UDPAddr{})
	sess.ExternalIP = advertiseIP
	sess.SecureRTP = 2
	sess.DTLSConf = media.DTLSConfig{
		Certificates: []tls.Certificate{cert},
		// The peer must present a certificate so its fingerprint can be
		// checked (RFC 5763 §5): diago verifies as DTLS server too.
		ServerClientAuth: media.ServerClientAuthRequireCert,
		// Offer actpass, answer active, as a browser does (RFC 5763 §5).
		// diago passes true when a remote address is already known, that
		// is, when this SDP answers.
		SDPSetupRole: func(answering bool) string {
			if answering {
				return webrtc.SetupActive
			}
			return webrtc.SetupActpass
		},
	}
	return sess, &webrtcLeg{transport: tr, done: make(chan struct{})}, nil
}

// awaitWebRTC waits for a WebRTC leg to settle before a media operation;
// a no-op on a plain RTP call.
func (d *Diago) awaitWebRTC(ctx context.Context, c *call) error {
	// Every media step comes through here: a failed re-INVITE media
	// update is reported by the next one, whatever it checks.
	if err := c.media.load().err; err != nil {
		return err
	}
	if c.webrtc == nil {
		return nil
	}
	if err := c.webrtc.await(ctx); err != nil {
		return fmt.Errorf("diago %q: %w", d.name, err)
	}
	return nil
}

// decorateWebRTC adds the ICE and bundle attributes to a local SDP when the
// call has a WebRTC leg, plus the `video=recvonly` section to an offer and
// the offered audio mid to an answer.
func (d *Diago) decorateWebRTC(c *call, sdp []byte, offer bool, mid string) ([]byte, error) {
	if c.webrtc == nil {
		return sdp, nil
	}
	l := c.webrtc.transport.Local()
	l.Video = offer && strings.EqualFold(d.cfg.Video, "recvonly")
	l.Mid = mid
	out, err := webrtc.Decorate(sdp, l)
	if err != nil {
		return nil, fmt.Errorf("diago %q: webrtc SDP: %w", d.name, err)
	}
	return out, nil
}

// startWebRTC runs after RemoteSDP accepted the peer's description:
// validate it as a WebRTC description, install the candidates, start
// connectivity checks (controlling when this endpoint offered), and in the
// background wait for the pair, run the DTLS-SRTP handshake, then arm RTP.
// Errors are kept on the leg and surface through WebRTCState and the media
// checks.
func (d *Diago) startWebRTC(c *call, body []byte, controlling bool) {
	leg := c.webrtc
	if leg == nil {
		return
	}
	leg.mu.Lock()
	if leg.started {
		leg.mu.Unlock()
		return
	}
	leg.started = true
	leg.mu.Unlock()

	remote, err := webrtc.ParseRemote(body)
	if err != nil {
		leg.fail(err)
		log.Printf("diago %q: %v", d.name, err)
		return
	}
	if err := leg.transport.Connect(remote, controlling); err != nil {
		leg.fail(err)
		log.Printf("diago %q: %v", d.name, err)
		return
	}
	go func() {
		if err := leg.transport.AwaitConnect(d.ctx); err != nil {
			leg.fail(err)
			return
		}
		// pion's AwaitConnect may pick the connected channel over a
		// cancelled context; do not enter the handshake on a stopped
		// endpoint.
		if err := d.ctx.Err(); err != nil {
			leg.fail(fmt.Errorf("webrtc: %w", err))
			return
		}
		// Finalize runs the handshake on the RTP conn. It is unbounded;
		// Stop closes the demux, which fails the read and returns it.
		if err := c.mediaSession().Finalize(); err != nil {
			leg.fail(fmt.Errorf("dtls: %w", err))
			return
		}
		leg.mu.Lock()
		leg.dtlsDone = true
		leg.mu.Unlock()
		d.initRTP(c)
		leg.settle()
	}()
}

// WebRTCState implements Endpoint.
func (d *Diago) WebRTCState() WebRTCState { return webrtcState(d.currentCall) }

// AwaitMedia implements Endpoint: on a WebRTC leg it blocks until ICE and
// the DTLS-SRTP handshake settled, so a media step right after the ACK
// reads, writes and asserts against an armed session. Plain RTP returns
// at once.
func (d *Diago) AwaitMedia(ctx context.Context) error { return d.awaitWebRTC(ctx, d.currentCall) }

func webrtcState(c *call) WebRTCState {
	if c == nil || c.webrtc == nil {
		return WebRTCState{}
	}
	leg := c.webrtc
	leg.mu.Lock()
	defer leg.mu.Unlock()
	st := WebRTCState{
		ICE:       leg.transport.State(),
		Connected: leg.transport.Connected(),
		DTLSDone:  leg.dtlsDone,
		Err:       leg.err,
	}
	if st.Err == nil && !leg.started {
		st.Err = errors.New("no WebRTC description received")
	}
	return st
}
