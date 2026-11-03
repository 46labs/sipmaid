package endpoint

import (
	"slices"
	"sync"
	"time"

	"github.com/pion/rtp"
)

// A sender declares each scheduled frame's due time before writing it
// (declare, by SSRC); the transport stamps the write before it reaches the
// wire into the run's SendLedger, so the record exists before the packet
// can arrive; a receiver of the same run looks it up by the packet's header.
// rtp_continuous and rtp_max_gap then time the path, not sipmaid's own
// process stalls.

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
	recs := slices.DeleteFunc(slices.Clone(l.late[sentKey{h.SequenceNumber, h.Timestamp, h.PayloadType}]), func(r sentRecord) bool {
		return now.Sub(r.at) >= sentTTL // pruned on the next write
	})
	for _, r := range recs {
		if r.ssrc == h.SSRC {
			return r.late
		}
	}
	if len(recs) == 1 {
		return recs[0].late
	}
	return 0
}

// SetSendLedger shares l with the other endpoints of the run, so each
// receiver tells their scheduled frames' lateness from the path's. Before
// Start.
func (d *Diago) SetSendLedger(l *SendLedger) { d.sendLedger = l }
