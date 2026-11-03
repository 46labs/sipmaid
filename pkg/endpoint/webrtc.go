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
	"time"

	"github.com/emiago/diago/media"

	"github.com/46labs/sipmaid/pkg/webrtc"
)

// WebRTCState is what the media property assertions read for a
// `media=webrtc` endpoint: ICE connection state, whether the DTLS-SRTP
// handshake completed, and the first error on the way there.
type WebRTCState struct {
	// Started is set once the peer's description started the leg.
	Started   bool
	ICE       string
	Connected bool
	DTLSDone  bool
	Err       error
}

// webrtcLeg is a call's ICE media state beside its diago MediaSession: a
// WebRTC leg (ICE, then DTLS-SRTP), or with plain an ICE-only leg on a plain
// RTP call (`ice=true`) that arms RTP once ICE connects.
type webrtcLeg struct {
	transport *webrtc.Transport
	plain     bool

	mu       sync.Mutex
	started  bool
	dtlsDone bool
	// armed is set once RTP may run: after the handshake, or for a plain leg
	// once ICE connected.
	armed bool
	// remoteUfrag is the peer's ufrag the leg connected with; a later
	// description with another is an ICE restart.
	remoteUfrag string
	err         error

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

// ready reports whether RTP may run on the leg.
func (l *webrtcLeg) ready() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.armed
}

// isStarted reports whether a remote description was already applied. A
// later SDP on the same call (a 200 after a 183 with SDP) must not reach
// RemoteSDP: it would replace the DTLS conn and the finalizer under the
// handshake goroutine (media_session.go, Finalize).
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
	tr.OnRTPWrite(d.sendLedger.stamp)
	cert, err := generateSelfSignedCert(d.advHost)
	if err != nil {
		_ = tr.Close()
		return nil, nil, fmt.Errorf("generate DTLS certificate: %w", err)
	}
	sess := listenerSession(tr.RTP(), tr.RTCP())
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

// newICEMediaSession builds a plain RTP MediaSession on an ICE transport's
// conns (`ice=true`): RTP and RTCP multiplexed on the selected pair, no DTLS.
func (d *Diago) newICEMediaSession(bindIP, advertiseIP net.IP) (*media.MediaSession, *webrtcLeg, error) {
	tr, err := webrtc.New(bindIP, advertiseIP)
	if err != nil {
		return nil, nil, err
	}
	tr.OnRTPWrite(d.sendLedger.stamp)
	sess := listenerSession(tr.RTP(), tr.RTCP())
	sess.ExternalIP = advertiseIP
	return sess, &webrtcLeg{transport: tr, plain: true, done: make(chan struct{})}, nil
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
	if c.webrtc.plain {
		out, err := webrtc.DecorateICE(sdp, c.webrtc.transport.Local())
		if err != nil {
			return nil, fmt.Errorf("diago %q: ICE SDP: %w", d.name, err)
		}
		return out, nil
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

	parse := webrtc.ParseRemote
	if leg.plain {
		parse = webrtc.ParseRemoteICE
	}
	remote, err := parse(body)
	if err != nil {
		leg.fail(err)
		log.Printf("diago %q: %v", d.name, err)
		return
	}
	leg.mu.Lock()
	leg.remoteUfrag = remote.Ufrag
	leg.mu.Unlock()
	// Against an ICE-lite peer the full agent controls, offerer or not
	// (RFC 8445 §6.1.1).
	if err := leg.transport.Connect(remote, controlling || remote.Lite); err != nil {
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
		if leg.plain {
			leg.mu.Lock()
			leg.armed = true
			leg.mu.Unlock()
			d.initRTP(c)
			leg.settle()
			return
		}
		// Finalize runs the handshake on the RTP conn. It is unbounded;
		// Stop closes the demux, which fails the read and returns it.
		if err := c.mediaSession().Finalize(); err != nil {
			leg.fail(fmt.Errorf("dtls: %w", err))
			return
		}
		leg.mu.Lock()
		leg.dtlsDone, leg.armed = true, true
		leg.mu.Unlock()
		d.initRTP(c)
		leg.settle()
	}()
}

func webrtcState(c *call) WebRTCState {
	if c == nil || c.webrtc == nil {
		return WebRTCState{}
	}
	leg := c.webrtc
	leg.mu.Lock()
	defer leg.mu.Unlock()
	st := WebRTCState{
		Started:   leg.started,
		ICE:       leg.transport.State(),
		Connected: leg.transport.Connected(),
		DTLSDone:  leg.dtlsDone,
		Err:       leg.err,
	}
	if st.Err == nil && !leg.started {
		st.Err = errors.New("no ICE description received")
	}
	return st
}

// iceArmWait bounds how long a re-INVITE waits for a plain ICE leg that is
// still connecting to arm RTP, so the exchange can fork its session.
const iceArmWait = 5 * time.Second

// awaitICE waits, at most iceArmWait, for a started plain ICE leg to settle:
// a re-INVITE right after the ACK otherwise finds no RTP to fork and leaves
// its media change unapplied. A leg that does not arm in time fails, so the
// change cannot pass unapplied. Not from the media owner goroutine.
func (d *Diago) awaitICE(c *call) error {
	leg := c.webrtc
	if leg == nil || !leg.plain || !leg.isStarted() {
		return nil
	}
	ctx, cancel := context.WithTimeout(d.ctx, iceArmWait)
	defer cancel()
	if err := leg.await(ctx); err != nil {
		leg.fail(err)
		return fmt.Errorf("diago %q: re-INVITE before ICE armed: %w", d.name, err)
	}
	return nil
}

// checkICERestart fails a plain ICE leg on a later offer or answer that
// restarts ICE (another ufrag, RFC 8839 §4.4.1.1.2) or drops it: the leg
// keeps its selected pair and supports neither. SDP outside offer/answer (an
// OPTIONS capability body) is not checked.
func (d *Diago) checkICERestart(c *call, role SDPRole, body []byte) {
	if role != SDPRoleOffer && role != SDPRoleAnswer {
		return
	}
	leg := c.webrtc
	if leg == nil || !leg.plain {
		return
	}
	leg.mu.Lock()
	ufrag := leg.remoteUfrag // set once the leg started
	leg.mu.Unlock()
	if ufrag == "" {
		return
	}
	switch remote, err := webrtc.ParseRemoteICE(body); {
	case err != nil:
		leg.fail(fmt.Errorf("ice: a later description dropped ICE: %w", err))
	case remote.Ufrag != ufrag:
		leg.fail(fmt.Errorf("ice: the peer restarted ICE (ufrag %q to %q), which this leg does not support", ufrag, remote.Ufrag))
	}
}
