package endpoint

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/types"
)

// withOriginLine is body with its o=- 100 100 line's numbers replaced.
func withOriginLine(body []byte, origin string) []byte {
	return []byte(strings.Replace(string(body), "o=- 100 100", origin, 1))
}

func originOf(t *testing.T, body []byte) string {
	t.Helper()

	org, ok := sdp.ParseOrigin(body)
	require.True(t, ok)

	return org.String()
}

// stamper stamps bodies on one call as stampSent does, returning the o= line.
func stamper(t *testing.T, o *mediaOwner) func(name, parent string, seed bool, body []byte) string {
	t.Helper()

	return func(name, parent string, seed bool, body []byte) string {
		return originOf(t, o.stampOrigin(name, parent, seed, body))
	}
}

func TestStampOrigin(t *testing.T) {
	t.Parallel()

	var (
		offer = sdesOffer("")
		hold  = applySDP(offer, &types.SDPConfig{Direction: dirSendonly})
		stamp = stamper(t, &mediaOwner{})
	)

	require.Equal(t, "o=- 100 100 IN IP4 10.0.0.1", stamp("default", "", false, offer), "the first body sets the call's origin")
	assert.Equal(t, "o=- 100 100 IN IP4 10.0.0.1", stamp("default", "", false, offer), "the same description keeps its version")
	assert.Equal(t, "o=- 100 101 IN IP4 10.0.0.1", stamp("default", "", false, hold), "a changed description goes one ahead")
	assert.Equal(t, "o=- 100 101 IN IP4 10.0.0.1", stamp("default", "", false, withOriginLine(hold, "o=- 555 7")),
		"a fork's render, the same description under another session ID and version, keeps the call's")
	assert.Equal(t, "o=- 100 102 IN IP4 10.0.0.1", stamp("default", "", false, withOriginLine(offer, "o=- 100 140")),
		"a changed render far ahead still goes one ahead")
}

// Each dialog keeps its own version: another dialog's descriptions in
// between neither move it nor make a repeat look changed.
func TestStampOriginPerDialog(t *testing.T) {
	t.Parallel()

	var (
		offer    = sdesOffer("")
		inactive = applySDP(offer, &types.SDPConfig{Direction: dirInactive})
		hold     = applySDP(offer, &types.SDPConfig{Direction: dirSendonly})
		stamp    = stamper(t, &mediaOwner{})
	)

	// A UAS answering one INVITE on two branches: branch zero is the dialog
	// itself, branch b a sibling with no INVITE of this side's to start from.
	require.Equal(t, "o=- 100 100 IN IP4 10.0.0.1", stamp("default", "", false, offer), "branch zero's preview")
	assert.Equal(t, "o=- 100 100 IN IP4 10.0.0.1", stamp("default#b", "default", false, inactive), "branch b's first starts at the call's highest version")
	assert.Equal(t, "o=- 100 100 IN IP4 10.0.0.1", stamp("default", "", false, offer), "branch zero's 200 repeats its preview")
	assert.Equal(t, "o=- 100 101 IN IP4 10.0.0.1", stamp("default#b", "default", false, offer), "branch b goes one ahead of its own")
	assert.Equal(t, "o=- 100 101 IN IP4 10.0.0.1", stamp("default", "", false, hold), "and so does branch zero, from its own")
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

	require.Equal(t, "o=- 100 100 IN IP4 10.0.0.1", stamp("default", "", true, offer), "the INVITE")
	assert.Equal(t, "o=- 100 101 IN IP4 10.0.0.1", stamp("default", "", false, inactive), "an UPDATE to branch zero")
	assert.Equal(t, "o=- 100 100 IN IP4 10.0.0.1", stamp("default#b", "default", false, offer), "branch b's re-offer repeats the INVITE")
	assert.Equal(t, "o=- 100 101 IN IP4 10.0.0.1", stamp("default#b", "default", false, inactive), "and goes one ahead of it on a change")
}

// An INVITE retried after a challenge forks anew: its branches start from
// the retry, not from the INVITE the challenge answered.
func TestStampOriginRetriedInvite(t *testing.T) {
	t.Parallel()

	var (
		offer    = sdesOffer("")
		inactive = applySDP(offer, &types.SDPConfig{Direction: dirInactive})
		o        = &mediaOwner{}
		stamp    = stamper(t, o)
	)

	require.Equal(t, "o=- 100 100 IN IP4 10.0.0.1", stamp("default", "", true, offer), "the challenged INVITE")
	delete(o.seeds, "default") // dropForkSeed, as the retry goes out
	assert.Equal(t, "o=- 100 101 IN IP4 10.0.0.1", stamp("default", "", true, inactive), "the retry, changed")
	assert.Equal(t, "o=- 100 102 IN IP4 10.0.0.1", stamp("default#b", "default", false, offer), "branch b's re-offer goes one ahead of the retry")

	// A bodyless retry leaves its branches nothing to continue.
	delete(o.seeds, "default")
	assert.Equal(t, "o=- 100 102 IN IP4 10.0.0.1", stamp("default#c", "default", false, offer), "branch c's first starts at the call's highest version")
}

func TestStampOriginWithoutOrigin(t *testing.T) {
	t.Parallel()

	o := &mediaOwner{}
	bare := []byte(strings.Replace(string(sdesOffer("")), "o=- 100 100 IN IP4 10.0.0.1\r\n", "", 1))

	assert.Equal(t, bare, o.stampOrigin("default", "", false, bare), "a body without an o= line goes out as it is")
	assert.False(t, o.originSet, "and sets no origin")
}

func TestStampOriginAnswererOwnsItsID(t *testing.T) {
	t.Parallel()

	// diago took the offerer's session ID 7 from RemoteSDP before rendering.
	o := &mediaOwner{committed: sdesAnswer("", "10.0.0.2", "50000", keyF)}
	answer := withOriginLine(sdesOffer(""), "o=- 7 8")

	first, ok := sdp.ParseOrigin(o.stampOrigin("default", "", false, answer))
	require.True(t, ok)
	assert.NotEqual(t, uint64(7), first.ID, "the answer's origin is not the offerer's")

	next, _ := sdp.ParseOrigin(o.stampOrigin("default", "", false, answer))
	assert.Equal(t, first, next, "and the same answer again keeps the call's session ID and version")
}
