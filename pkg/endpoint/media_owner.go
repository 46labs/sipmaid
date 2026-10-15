package endpoint

import (
	"errors"
	"sync"
	"sync/atomic"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"

	"github.com/46labs/sipmaid/pkg/dialog"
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
	down    bool
	pending *exchange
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
}

var _ RTPReaderWriter = (*rtpPath)(nil)

func (p *rtpPath) current() (ObservingRTPSession, *media.RTPSession) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return ObservingRTPSession{inner: p.rtp, observer: p.obs}, p.rtp
}

// ReadRTP reads outside the lock, so a swap never waits on a blocked read.
// A read that failed across a swap is retried on the new session.
func (p *rtpPath) ReadRTP(buf []byte, pkt *rtp.Packet) (int, error) {
	cur, sess := p.current()
	n, err := cur.ReadRTP(buf, pkt)
	if err != nil {
		if now, nowSess := p.current(); nowSess != sess {
			return now.ReadRTP(buf, pkt)
		}
	}
	return n, err
}

func (p *rtpPath) WriteRTP(pkt *rtp.Packet) error {
	p.mu.RLock()
	cur := ObservingRTPSession{inner: p.rtp, observer: p.obs}
	stale := int(pkt.PayloadType) == p.stalePT
	p.mu.RUnlock()
	if stale {
		return nil
	}
	return cur.WriteRTP(pkt)
}

// setRTP points the path at rtp; stalePT is the payload type the switch
// retired, -1 when none.
func (p *rtpPath) setRTP(rtp *media.RTPSession, stalePT int) {
	p.mu.Lock()
	p.rtp, p.stalePT = rtp, stalePT
	p.mu.Unlock()
}

func (p *rtpPath) setObserver(obs RTPObserver) {
	p.mu.Lock()
	p.obs = obs
	p.mu.Unlock()
}
