package endpoint

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/types"
)

// withOriginLine is body with its o=- 100 100 line's numbers replaced.
func withOriginLine(body []byte, origin string) []byte {
	return []byte(strings.Replace(string(body), "o=- 100 100", origin, 1))
}

// stamper stamps bodies on one call as stampSent does, returning the o=
// line with each session ID named by first appearance: s1, s2, ...
func stamper(t *testing.T, o *mediaOwner) func(name, parent string, seed bool, body []byte) string {
	t.Helper()

	ids := map[uint64]string{}
	return func(name, parent string, seed bool, body []byte) string {
		org, ok := sdp.ParseOrigin(o.stampOrigin(name, parent, seed, body))
		require.True(t, ok)
		if _, ok := ids[org.ID]; !ok {
			ids[org.ID] = fmt.Sprintf("s%d", len(ids)+1)
		}
		return strings.Replace(org.String(), fmt.Sprintf(" %d ", org.ID), " "+ids[org.ID]+" ", 1)
	}
}

func TestStampOrigin(t *testing.T) {
	t.Parallel()

	var (
		offer = sdesOffer("")
		hold  = applySDP(offer, &types.SDPConfig{Direction: dirSendonly})
		stamp = stamper(t, &mediaOwner{})
	)

	require.Equal(t, "o=- s1 100 IN IP4 10.0.0.1", stamp("default", "", false, offer), "the first body sets the dialog's origin")
	assert.Equal(t, "o=- s1 100 IN IP4 10.0.0.1", stamp("default", "", false, offer), "the same description keeps its version")
	assert.Equal(t, "o=- s1 101 IN IP4 10.0.0.1", stamp("default", "", false, hold), "a changed description goes one ahead")
	assert.Equal(t, "o=- s1 101 IN IP4 10.0.0.1", stamp("default", "", false, withOriginLine(hold, "o=- 555 7")),
		"a fork's render, the same description under another session ID and version, keeps the dialog's")
	assert.Equal(t, "o=- s1 102 IN IP4 10.0.0.1", stamp("default", "", false, withOriginLine(offer, "o=- 100 140")),
		"a changed render far ahead still goes one ahead")
}

// Each dialog that is not a UAC's fork branch is a session of its own: a
// call on another @dialog, and a UAS's sibling branch, get their own session
// ID, so no two descriptions share an ID and version.
func TestStampOriginPerDialog(t *testing.T) {
	t.Parallel()

	var (
		offer    = sdesOffer("")
		inactive = applySDP(offer, &types.SDPConfig{Direction: dirInactive})
		hold     = applySDP(offer, &types.SDPConfig{Direction: dirSendonly})
	)

	t.Run("a UAS answering one INVITE on two branches", func(t *testing.T) {
		t.Parallel()
		stamp := stamper(t, &mediaOwner{})
		require.Equal(t, "o=- s1 100 IN IP4 10.0.0.1", stamp("default", "", false, offer), "branch zero's preview")
		assert.Equal(t, "o=- s2 100 IN IP4 10.0.0.1", stamp("default#b", "default", false, inactive), "branch b's first, a session of its own")
		assert.Equal(t, "o=- s1 100 IN IP4 10.0.0.1", stamp("default", "", false, offer), "branch zero's 200 repeats its preview")
		assert.Equal(t, "o=- s2 101 IN IP4 10.0.0.1", stamp("default#b", "default", false, offer), "branch b goes one ahead of its own")
		assert.Equal(t, "o=- s1 101 IN IP4 10.0.0.1", stamp("default", "", false, hold), "and so does branch zero, from its own")
	})
	t.Run("two calls on @dialog", func(t *testing.T) {
		t.Parallel()
		stamp := stamper(t, &mediaOwner{})
		require.Equal(t, "o=- s1 100 IN IP4 10.0.0.1", stamp("default", "", true, offer), "call 1's INVITE")
		assert.Equal(t, "o=- s1 101 IN IP4 10.0.0.1", stamp("default", "", false, hold), "call 1's hold")
		assert.Equal(t, "o=- s2 100 IN IP4 10.0.0.1", stamp("consult", "", true, offer), "call 2's INVITE, a session of its own")
		assert.Equal(t, "o=- s2 101 IN IP4 10.0.0.1", stamp("consult", "", false, hold), "call 2's hold")
		assert.Equal(t, "o=- s1 102 IN IP4 10.0.0.1", stamp("default", "", false, offer), "call 1's resume")
	})
}

// A UAC's forked INVITE: a branch that answers after branch zero changed
// the description starts from the INVITE, which every branch received.
func TestStampOriginForkedInvite(t *testing.T) {
	t.Parallel()

	var (
		offer    = sdesOffer("")
		inactive = applySDP(offer, &types.SDPConfig{Direction: dirInactive})
		stamp    = stamper(t, &mediaOwner{})
	)

	require.Equal(t, "o=- s1 100 IN IP4 10.0.0.1", stamp("default", "", true, offer), "the INVITE")
	assert.Equal(t, "o=- s1 101 IN IP4 10.0.0.1", stamp("default", "", false, inactive), "an UPDATE to branch zero")
	assert.Equal(t, "o=- s1 100 IN IP4 10.0.0.1", stamp("default#b", "default", false, offer), "branch b's re-offer repeats the INVITE")
	assert.Equal(t, "o=- s1 101 IN IP4 10.0.0.1", stamp("default#b", "default", false, inactive), "and goes one ahead of it on a change")
}

// An INVITE retried after a challenge forks anew: its branches start from
// the retry, not from the INVITE the challenge answered, nor from what a
// branch with the same To-tag sent before it.
func TestStampOriginRetriedInvite(t *testing.T) {
	t.Parallel()

	var (
		offer    = sdesOffer("")
		inactive = applySDP(offer, &types.SDPConfig{Direction: dirInactive})
		o        = &mediaOwner{}
		stamp    = stamper(t, o)
	)

	require.Equal(t, "o=- s1 100 IN IP4 10.0.0.1", stamp("default", "", true, offer), "the challenged INVITE")
	require.Equal(t, "o=- s1 101 IN IP4 10.0.0.1", stamp("default#b", "default", false, inactive), "branch b's UPDATE before the challenge")
	o.dropFork("default") // dropForkSeed, as the retry goes out
	assert.Equal(t, "o=- s1 100 IN IP4 10.0.0.1", stamp("default", "", true, offer), "the retry repeats the INVITE")
	assert.Equal(t, "o=- s1 100 IN IP4 10.0.0.1", stamp("default#b", "default", false, offer), "branch b, back with its old tag, starts from the retry")

	o.dropFork("default")
	assert.Equal(t, "o=- s1 101 IN IP4 10.0.0.1", stamp("default", "", true, inactive), "a retry that changed")
	assert.Equal(t, "o=- s1 102 IN IP4 10.0.0.1", stamp("default#c", "default", false, offer), "branch c's re-offer goes one ahead of it")

	// A bodyless retry leaves its branches nothing to continue.
	o.dropFork("default")
	assert.Equal(t, "o=- s2 100 IN IP4 10.0.0.1", stamp("default#c", "default", false, offer), "branch c's first is a session of its own")
}

func TestStampOriginWithoutOrigin(t *testing.T) {
	t.Parallel()

	o := &mediaOwner{}
	bare := []byte(strings.Replace(string(sdesOffer("")), "o=- 100 100 IN IP4 10.0.0.1\r\n", "", 1))

	assert.Equal(t, bare, o.stampOrigin("default", "", false, bare), "a body without an o= line goes out as it is")
	assert.Empty(t, o.origins, "and sets no origin")
}

// Answering calls each get their own session ID, never the offerer's, however
// many start in the same second.
func TestStampOriginAnswererOwnsItsID(t *testing.T) {
	t.Parallel()

	// diago took the offerer's session ID 7 from RemoteSDP before rendering.
	answer := withOriginLine(sdesOffer(""), "o=- 7 8")
	seen := map[uint64]bool{}
	for range 3 {
		o := &mediaOwner{committed: sdesAnswer("", "10.0.0.2", "50000", keyF)}
		first, ok := sdp.ParseOrigin(o.stampOrigin("default", "", false, answer))
		require.True(t, ok)
		assert.NotEqual(t, uint64(7), first.ID, "the answer's origin is not the offerer's")
		assert.False(t, seen[first.ID], "nor another call's")
		seen[first.ID] = true

		next, _ := sdp.ParseOrigin(o.stampOrigin("default", "", false, answer))
		assert.Equal(t, first, next, "and the same answer again keeps the dialog's session ID and version")
	}
}

// A call that never sent an initial INVITE's SDP, as a signaling-only
// benchmark call, starts no media owner to forget a seed.
func TestDropForkSeedLeavesOwnerUnstarted(t *testing.T) {
	t.Parallel()

	c := &call{media: &mediaOwner{}}
	c.dropForkSeed(&dialog.State{Name: "default"})
	assert.Nil(t, c.media.reqs, "no owner goroutine")
}
