package endpoint

import (
	"sync"
	"time"

	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
)

// Senders declare each frame's due time, the transport stamps the write into
// the run's SendLedger before it hits the wire, and receivers subtract that
// lateness, so rtp_continuous and rtp_max_gap time the path, not our stalls.

var declared = struct {
	sync.Mutex
	due map[uint32]time.Time // SSRC → the frame being written
}{due: map[uint32]time.Time{}}

// declare says the next frame written on ssrc was due at due, until done
// is called.
func declare(ssrc uint32, due time.Time) (done func()) {
	declared.Lock()
	declared.due[ssrc] = due
	declared.Unlock()
	return func() {
		declared.Lock()
		delete(declared.due, ssrc)
		declared.Unlock()
	}
}

// writeDue writes one frame due at due, declared for the ledger.
func writeDue(w *media.RTPPacketWriter, due time.Time, payload []byte, step uint32, marker bool, pt uint8) error {
	defer declare(w.SSRC, due)()
	_, err := w.WriteSamples(payload, step, marker, pt)
	return err
}

// SendLedger keeps how late one run's endpoints wrote their scheduled RTP
// frames. Every controlled endpoint of a run shares one (SetSendLedger), so
// a receiver reads only its own run's sends.
type SendLedger struct {
	mu    sync.Mutex
	late  map[sentKey][]sentRecord
	order []sentKey // oldest first, for expiry
}

type sentKey struct {
	seq uint16
	ts  uint32
	pt  uint8
}

type sentRecord struct {
	ssrc uint32
	late time.Duration
	at   time.Time
}

// sentTTL bounds how long a record waits for its packet to arrive.
const sentTTL = 10 * time.Second

// NewSendLedger returns an empty ledger for one run.
func NewSendLedger() *SendLedger { return &SendLedger{late: map[sentKey][]sentRecord{}} }

// stamp records p's write at once, when its sender declared it. A nil
// ledger records nothing.
func (l *SendLedger) stamp(p []byte) {
	if l == nil {
		return
	}
	var h rtp.Header
	if _, err := h.Unmarshal(p); err == nil {
		l.wrote(h, time.Now())
	}
}

// wrote records how late the frame h carries is written at now.
func (l *SendLedger) wrote(h rtp.Header, now time.Time) {
	declared.Lock()
	due, ok := declared.due[h.SSRC]
	declared.Unlock()
	if !ok {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for len(l.order) > 0 {
		k := l.order[0]
		recs := l.late[k]
		if len(recs) > 0 && now.Sub(recs[0].at) < sentTTL {
			break
		}
		if len(recs) <= 1 {
			delete(l.late, k)
		} else {
			l.late[k] = recs[1:]
		}
		l.order = l.order[1:]
	}
	k := sentKey{h.SequenceNumber, h.Timestamp, h.PayloadType}
	l.late[k] = append(l.late[k], sentRecord{ssrc: h.SSRC, late: max(now.Sub(due), 0), at: now})
	l.order = append(l.order, k)
}

// lateness is how late the frame h carries was written in this run: by its
// SSRC, or, when a relay rewrote the SSRC, the one frame sent with its
// sequence, timestamp and payload type. Zero for a packet no scheduled
// write of the run sent, and on a nil ledger.
func (l *SendLedger) lateness(h rtp.Header) time.Duration {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	var live int
	var only time.Duration
	for _, r := range l.late[sentKey{h.SequenceNumber, h.Timestamp, h.PayloadType}] {
		if now.Sub(r.at) >= sentTTL {
			continue // pruned on the next write
		}
		if r.ssrc == h.SSRC {
			return r.late
		}
		live, only = live+1, r.late
	}
	if live == 1 {
		return only
	}
	return 0
}

// SetSendLedger shares l with the other endpoints of the run, so each
// receiver tells their scheduled frames' lateness from the path's. Before
// Start.
func (d *Diago) SetSendLedger(l *SendLedger) { d.sendLedger = l }
