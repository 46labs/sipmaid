package endpoint

import (
	"bytes"
	"time"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/sdp"
)

// dialogOrigin is a dialog's o= version and the last body stamped with it.
type dialogOrigin struct {
	version uint64
	stamped []byte
}

// stampSent gives body, a generated SDP that goes on a message on dialog ds,
// the call's o= (stampOrigin); seed marks an initial INVITE's SDP, which the
// INVITE's fork branches start from. Call it only for an SDP that is sent: a
// body stamped and dropped would use up a version.
func (c *call) stampSent(ds *dialog.State, seed bool, body []byte) []byte {
	var name, parent string
	if ds != nil {
		name, parent = ds.Name, ds.ForkParent
	}
	c.media.do(func() { body = c.media.stampOrigin(name, parent, seed, body) })

	return body
}

// dropForkSeed forgets the SDP of dialog ds's last initial INVITE as a new
// one goes out on it, such as the retry after a challenge, which forks anew.
func (c *call) dropForkSeed(ds *dialog.State) {
	if ds == nil {
		return
	}
	c.media.do(func() { delete(c.media.seeds, ds.Name) })
}

// stampOrigin gives body the call's o= line (RFC 3264 §8): one session ID
// for the call, and the version of the dialog's last stamped body when body
// is the same description, else that version plus one. A dialog's first body
// continues its fork parent's seed, the initial INVITE every branch
// received, else starts at the call's highest version. A body without a
// well-formed o= line goes out as it is. Owner goroutine.
func (o *mediaOwner) stampOrigin(name, parent string, seed bool, body []byte) []byte {
	org, ok := sdp.ParseOrigin(body)
	if !ok {
		return body
	}

	if !o.originSet {
		// An answerer's diago took the offerer's session ID from
		// RemoteSDP; the call needs its own (RFC 4566 §5.2).
		id := org.ID
		if peer, ok := sdp.ParseOrigin(o.committed); ok && peer.ID == id {
			id = ntpNow()
			if id == peer.ID {
				id++
			}
		}
		o.sessID, o.latest, o.originSet = id, org.Version, true
	}

	last, ok := o.origins[name]
	if !ok {
		if last, ok = o.seeds[parent]; !ok {
			last = dialogOrigin{version: o.latest}
		}
	}

	stamped := withOrigin(body, o.sessID, last.version)
	if last.stamped != nil && !bytes.Equal(stamped, last.stamped) {
		last.version++
		stamped = withOrigin(body, o.sessID, last.version)
	}

	if o.origins == nil {
		o.origins, o.seeds = make(map[string]dialogOrigin), make(map[string]dialogOrigin)
	}
	cur := dialogOrigin{version: last.version, stamped: stamped}
	o.origins[name] = cur
	if seed {
		o.seeds[name] = cur
	}
	o.latest = max(o.latest, last.version)

	return stamped
}

// withOrigin is body with id and version in its o= line.
func withOrigin(body []byte, id, version uint64) []byte {
	return sdp.EditOrigin(body, func(org *sdp.Origin) { org.ID, org.Version = id, version })
}

// ntpNow is the current NTP-format seconds, the session ID RFC 4566 §5.2
// suggests.
func ntpNow() uint64 { return uint64(time.Now().Unix()) + 2208988800 }
