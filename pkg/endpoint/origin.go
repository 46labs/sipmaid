package endpoint

import (
	"bytes"
	"math/rand/v2"
	"strings"
	"sync/atomic"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/sdp"
)

// dialogOrigin is a dialog's o= session ID and version, and the last body
// stamped with them.
type dialogOrigin struct {
	id, version uint64
	stamped     []byte
}

// originIDs gives out session IDs: one count for the process, so no two of
// its dialogs share one, from a random start, so two processes are unlikely
// to (RFC 4566 §5.2). It stays below 2^63, as some peers read it signed.
var originIDs = func() *atomic.Uint64 {
	var n atomic.Uint64
	n.Store(rand.Uint64N(1 << 62))
	return &n
}()

// stampSent gives body, a generated SDP that goes on a message on dialog ds,
// the dialog's o= (stampOrigin); seed marks an initial INVITE's SDP, which the
// INVITE's fork branches start from. Call it only for an SDP the message
// carries: a body stamped and not sent uses up a version. Stamping comes
// before the send, so a send that fails uses one up too; its step fails.
func (c *call) stampSent(ds *dialog.State, seed bool, body []byte) []byte {
	var name, parent string
	if ds != nil {
		name, parent = ds.Name, ds.ForkParent
	}
	c.media.do(func() { body = c.media.stampOrigin(name, parent, seed, body) })

	return body
}

// dropForkSeed forgets the SDP of dialog ds's last initial INVITE, and the
// o= of its fork branches, as a new one goes out on it, such as the retry
// after a challenge, which forks anew: a branch that comes back with an old
// To-tag starts from the retry. A call that never sent one leaves its media
// owner unstarted.
func (c *call) dropForkSeed(ds *dialog.State) {
	if ds == nil || !c.media.seeded.Load() {
		return
	}
	c.media.do(func() { c.media.dropFork(ds.Name) })
}

// dropFork forgets parent's seed and its branches' o= (dialog.branchKey).
// Owner goroutine.
func (o *mediaOwner) dropFork(parent string) {
	delete(o.seeds, parent)
	for name := range o.origins {
		if strings.HasPrefix(name, parent+"#") {
			delete(o.origins, name)
		}
	}
}

// stampOrigin gives body its dialog's o= line (RFC 3264 §8): the dialog's
// session ID, and the version of the dialog's last stamped body when body is
// the same description, else that version plus one. A UAC's fork branch
// starts from the INVITE every branch received; any other new dialog, a
// UAS's sibling branch among them, is a session of its own and starts with
// a new session ID at body's version. A body without a well-formed o= line
// goes out as it is. Owner goroutine.
func (o *mediaOwner) stampOrigin(name, parent string, seed bool, body []byte) []byte {
	org, ok := sdp.ParseOrigin(body)
	if !ok {
		return body
	}

	last, ok := o.origins[name]
	if !ok {
		if last, ok = o.seeds[parent]; !ok {
			last = dialogOrigin{id: o.newSessionID(), version: org.Version}
		}
	}

	stamped := withOrigin(body, last.id, last.version)
	if last.stamped != nil && !bytes.Equal(stamped, last.stamped) {
		last.version++
		stamped = withOrigin(body, last.id, last.version)
	}

	if o.origins == nil {
		o.origins, o.seeds = make(map[string]dialogOrigin), make(map[string]dialogOrigin)
	}
	cur := dialogOrigin{id: last.id, version: last.version, stamped: stamped}
	o.origins[name] = cur
	if seed {
		o.seeds[name] = cur
		o.seeded.Store(true)
	}

	return stamped
}

// newSessionID is a session ID no other dialog of the process has. An
// answerer's diago took the offerer's ID from RemoteSDP; the new one is not
// that either.
func (o *mediaOwner) newSessionID() uint64 {
	peer, _ := sdp.ParseOrigin(o.committed)
	for {
		if id := originIDs.Add(1); id != peer.ID {
			return id
		}
	}
}

// withOrigin is body with id and version in its o= line.
func withOrigin(body []byte, id, version uint64) []byte {
	return sdp.EditOrigin(body, func(org *sdp.Origin) { org.ID, org.Version = id, version })
}
