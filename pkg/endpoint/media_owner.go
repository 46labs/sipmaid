package endpoint

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"

	"github.com/46labs/sipmaid/pkg/dialog"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
)

// mediaOwner runs every change to one call's media state on one goroutine,
// since diago's MediaSession guards none of its fields. Readers load the
// published mediaView. The zero value is ready; the goroutine starts lazily.
type mediaOwner struct {
	initOnce sync.Once
	reqs     chan func()
	quit     chan struct{}
	stopOnce sync.Once

	view atomic.Pointer[mediaView]

	// Owner-only state, touched inside do. down refuses requests after
	// teardown; pending is the open re-INVITE exchange, at most one.
	inbound map[*dialog.State][]byte
	// invited is the offer of the INVITE that opened each dialog, which a
	// fork branch with no offer of its own answers.
	invited map[*dialog.State][]byte
	down    bool
	pending *exchange

	// Key continuity (key_continuity.go). active is the local description
	// behind the running session's key: its last LocalSDP, or the render
	// of the fork it switched to. committed is the remote description the
	// running session last negotiated.
	active, committed []byte
	// The o= of each dialog (origin.go): its session ID, version and last
	// body stamped, and per dialog the SDP of its last initial INVITE, which
	// fork branches start from. seeded, read off the owner goroutine, is set
	// once a seed is kept.
	origins, seeds map[string]dialogOrigin
	seeded         atomic.Bool
	// diagoDir is this side's direction as the running session negotiated
	// it: a kept exchange may narrow it, not widen it.
	diagoDir string
	// renders counts LocalSDP calls on the running session, so a body
	// recorded as active is the one behind the key diago now holds.
	renders uint64
	// wishes is the direction this side last asked for with @sdp.direction
	// on each dialog: a re-INVITE or answer without one on that dialog keeps
	// it. invitedWish is the one each dialog's initial INVITE asked for, by
	// dialog name: its fork branches received that offer and keep it.
	wishes      map[*dialog.State]string
	invitedWish map[string]string

	// inbox is where the receive pump queues RTP for a window (rtp_inbox.go).
	inbox rtpInbox
}

// mediaView is what the owner last published. Immutable once published.
type mediaView struct {
	sess   *media.MediaSession
	rtp    *media.RTPSession
	path   *rtpPath
	reader *media.RTPPacketReader
	writer *media.RTPPacketWriter
	// err is a failed re-INVITE media update, reported by the next media step.
	err error
}

var emptyMediaView = &mediaView{}

// errMediaStopped reports a media request after the call's media was torn
// down.
var errMediaStopped = errors.New("call media is stopped")

func (o *mediaOwner) init() {
	o.initOnce.Do(func() {
		o.reqs = make(chan func())
		o.quit = make(chan struct{})
		go o.loop()
	})
}

func (o *mediaOwner) loop() {
	for {
		select {
		case fn := <-o.reqs:
			fn()
		case <-o.quit:
			return
		}
	}
}

// do runs fn on the owner goroutine and waits for it. fn must not call do.
// Reports false, without running fn, once the owner stopped.
func (o *mediaOwner) do(fn func()) bool {
	o.init()
	done := make(chan struct{})
	ran := false
	select {
	case o.reqs <- func() {
		defer close(done)
		if o.down {
			return
		}
		ran = true
		fn()
	}:
	case <-o.quit:
		return false
	}
	<-done
	return ran
}

// stop runs teardown as the owner's last request and ends the goroutine;
// later requests are refused. An owner that never ran a request starts no
// goroutine (signaling-only benchmark calls).
func (o *mediaOwner) stop(teardown func()) {
	o.stopOnce.Do(func() {
		idle := false
		// An idle owner needs only quit: do selects on a nil reqs.
		o.initOnce.Do(func() {
			o.quit = make(chan struct{})
			idle = true
		})
		if !idle {
			o.do(func() {
				teardown()
				o.down = true
			})
		}
		close(o.quit)
	})
}

// load returns the published view, never nil.
func (o *mediaOwner) load() *mediaView {
	if v := o.view.Load(); v != nil {
		return v
	}
	return emptyMediaView
}

// publish replaces the view. Owner goroutine only.
func (o *mediaOwner) publish(v mediaView) {
	o.view.Store(&v)
}

// rtpPath is the stable packet path the call's reader and writer are built
// on. The owner swaps the RTP session and observer under it, so a consumer
// holding the reader or writer across a loop follows the swap.
type rtpPath struct {
	mu  sync.RWMutex
	rtp *media.RTPSession
	obs RTPObserver
	// stalePT is the payload type a codec switch retired, -1 when none: a
	// frame from a writer not yet replaced is dropped, not mislabelled.
	stalePT int
	// muted drops every write while a kept-key exchange settled a direction
	// that does not send: the running session's own mode was not
	// renegotiated (key_continuity.go).
	muted atomic.Bool
	// inbox feeds ReadRTP; the pump fills it.
	inbox *rtpInbox
	// arrival is when the datagram the pump last read arrived.
	arrival func() time.Time
	// unknownPT hears, once per payload type, of RTP on a type the
	// session's codecs leave out; diago drops such a packet.
	unknownPT func(pt uint8)
	// g722 decodes the call's G.722 both ways for observers and recorders.
	g722 g722Streams
	// frames labels the frames received (frames_in_order); nil when not
	// tracked.
	frames *mediapkg.Frames
}

var _ RTPReaderWriter = (*rtpPath)(nil)

func (p *rtpPath) current() (ObservingRTPSession, *media.RTPSession) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return ObservingRTPSession{inner: p.rtp, observer: p.obs}, p.rtp
}

// ReadRTP returns the RTP the pump queued for an open window
// (rtpInbox.window), or a timeout after inboxPoll.
func (p *rtpPath) ReadRTP(buf []byte, pkt *rtp.Packet) (int, error) {
	n, _, err := p.inbox.read(buf, pkt)
	return n, err
}

// ReadRTPAudio is ReadRTP with the audio the call decoded for the packet,
// nil for a codec the reader decodes on its own (g722Streams).
func (p *rtpPath) ReadRTPAudio(buf []byte, pkt *rtp.Packet) (int, []int16, error) {
	return p.inbox.read(buf, pkt)
}

func (p *rtpPath) WriteRTP(pkt *rtp.Packet) error {
	p.mu.RLock()
	rtpSess := p.rtp
	cur := ObservingRTPSession{inner: rtpSess, observer: p.obs}
	stale := int(pkt.PayloadType) == p.stalePT
	p.mu.RUnlock()
	if stale || p.muted.Load() {
		return nil
	}
	// diago's RTPSession.WriteRTP returns holding its RTCP lock when a new
	// SSRC carries a type outside its codecs (rtp_session.go), stalling RTCP
	// and Close. Such a packet, an echoed CN stream say, goes out on the
	// media session, as the CN generator's do (comfort_noise.go).
	if sess := rtpSess.Sess; !hasPT(sess.Codecs, pkt.PayloadType) {
		cur.inner = sess
	}
	return cur.writeRTP(pkt, p.g722.decode(true, pkt, rtpSess.Sess.Codecs))
}

// setRTP points the path at sess; stalePT is the payload type the switch
// retired, -1 when none.
func (p *rtpPath) setRTP(sess *media.RTPSession, stalePT int) {
	p.mu.Lock()
	p.rtp, p.stalePT = sess, stalePT
	p.mu.Unlock()
}

func (p *rtpPath) setObserver(obs RTPObserver) {
	p.mu.Lock()
	p.obs = obs
	p.mu.Unlock()
}
