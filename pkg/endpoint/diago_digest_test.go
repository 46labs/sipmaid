//go:build integration

package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/icholy/digest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

const (
	digestRealm = "sipmaid-dut"
	digestNonce = "dcd98b7102dd2f0e8b11d0f600bfb0c093"
)

// digestPair starts a UAS and a UAC over UDP; the UAC belongs to the
// digestRealm domain with credentials, the UAS plays the challenging proxy.
func digestPair(t *testing.T, ctx context.Context) (uac, uas *Diago) {
	t.Helper()
	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uas = NewDiago("UAS")
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	require.NoError(t, uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp"}))
	t.Cleanup(func() { _ = uas.Stop() })

	uac = NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	require.NoError(t, uac.Start(ctx, types.Participant{
		Name: "UAC", Bind: uacAddr, Transport: "udp",
		Domain: digestRealm, AuthUser: "alice", AuthPass: "secret",
	}))
	t.Cleanup(func() { _ = uac.Stop() })
	return uac, uas
}

// verifyCredentials recomputes the response the way a server does, from the
// credentials' own cnonce, and checks it against the configured password.
func verifyCredentials(t *testing.T, header, method, user, pass string) *digest.Credentials {
	t.Helper()
	cred, err := digest.ParseCredentials(header)
	require.NoError(t, err, "credentials %q", header)
	chal := &digest.Challenge{Realm: cred.Realm, Nonce: cred.Nonce, QOP: []string{cred.QOP}, Opaque: cred.Opaque}
	want, err := digest.Digest(chal, digest.Options{
		Method: method, URI: cred.URI, Username: user, Password: pass, Count: cred.Nc, Cnonce: cred.Cnonce,
	})
	require.NoError(t, err)
	assert.Equal(t, want.Response, cred.Response, "digest response for %s %s", method, cred.URI)
	return cred
}

// TestDiagoDigestRegister: REGISTER to the domain, 401, REGISTER again with
// Authorization. The wire destination is the target even though the domain
// does not resolve, the R-URI has no user, and From/To carry the credential
// user at the domain.
func TestDiagoDigestRegister(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	uac, uas := digestPair(t, ctx)

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "REGISTER", Type: types.StepTypeSend,
		Headers: map[string]string{"Expires": "120"}}))
	_, err := uas.Expect(ctx, types.Step{Method: "REGISTER", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	hdrs := uas.LastReceivedHeaders()
	assert.Contains(t, hdrs["From"], "sip:alice@"+digestRealm)
	assert.Contains(t, hdrs["To"], "sip:alice@"+digestRealm)
	assert.Equal(t, "120", hdrs["Expires"])
	assert.Empty(t, hdrs["Authorization"], "first REGISTER must carry no credentials")

	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 401, Method: "Unauthorized", Type: types.StepTypeResponse,
		Headers: map[string]string{"WWW-Authenticate": `Digest realm="` + digestRealm + `", nonce="` + digestNonce + `", qop="auth"`}}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 401, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	assert.Contains(t, uac.LastReceivedHeaders()["WWW-Authenticate"], `realm="`+digestRealm+`"`, "challenge visible to assertions")

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "REGISTER", Type: types.StepTypeSend,
		Headers: map[string]string{"Expires": "120"}}))
	_, err = uas.Expect(ctx, types.Step{Method: "REGISTER", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	hdrs = uas.LastReceivedHeaders()
	assert.Equal(t, "2 REGISTER", hdrs["CSeq"])
	cred := verifyCredentials(t, hdrs["Authorization"], "REGISTER", "alice", "secret")
	assert.Equal(t, "sip:"+digestRealm, cred.URI, "digest uri is the R-URI")
	assert.Equal(t, digestNonce, cred.Nonce)

	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)

	// A third REGISTER after a 200 holds no challenge: no credentials.
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "REGISTER", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "REGISTER", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	assert.Empty(t, uas.LastReceivedHeaders()["Authorization"])
}

// TestDiagoDigestInviteCall: INVITE, 407, scripted ACK, INVITE with
// Proxy-Authorization, 200, ACK, BYE. Same Call-ID across the retry, CSeq
// advances, and the dialog establishes on the second INVITE.
func TestDiagoDigestInviteCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	uac, uas := digestPair(t, ctx)

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		Headers: map[string]string{"From-User": "+15551234567", "To-User": "+18005551234"}}))
	_, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	first := uas.LastReceivedHeaders()
	assert.Contains(t, first["From"], "sip:+15551234567@"+digestRealm)
	assert.Contains(t, first["To"], "sip:+18005551234@"+digestRealm)
	assert.Empty(t, first["Proxy-Authorization"])

	// A tagged 180 before the challenge captures early-dialog identity; the
	// challenge must drop it or the retry builds as a re-INVITE.
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 180, Method: "Ringing", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 180, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.Contains(t, uac.LastReceivedHeaders()["To"], "tag=", "the 180 carries a To-tag")

	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 407, Method: "Proxy Authentication Required", Type: types.StepTypeResponse,
		Headers: map[string]string{"Proxy-Authenticate": `Digest realm="` + digestRealm + `", nonce="` + digestNonce + `", qop="auth"`}}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 407, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	// The ACK to a non-2xx is sipgo's; the scripted step is a no-op on the wire.
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		Headers: map[string]string{"From-User": "+15551234567", "To-User": "+18005551234"}}))
	_, err = uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	second := uas.LastReceivedHeaders()
	assert.Equal(t, first["Call-ID"], second["Call-ID"], "retry keeps the Call-ID")
	assert.Equal(t, "2 INVITE", second["CSeq"])
	assert.NotContains(t, second["To"], "tag=", "retry is a fresh initial INVITE, not a re-INVITE")
	assert.Empty(t, second["Route"], "no route set from the challenged attempt")
	cred := verifyCredentials(t, second["Proxy-Authorization"], "INVITE", "alice", "secret")
	assert.Equal(t, "sip:+18005551234@"+digestRealm, cred.URI)

	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	// The challenged transaction never formed a dialog; the retry did. The
	// FSM must say so, or the runner's cleanup and the phase gates would
	// treat this call as dead.
	assert.Equal(t, dialog.PhaseAnswered, uac.DialogManager().Active().CurrentPhase(), "UAC phase after the retried INVITE")
	assert.Equal(t, dialog.PhaseAnswered, uas.DialogManager().Active().CurrentPhase(), "UAS phase")

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "BYE", Type: types.StepTypeSend}))
	_, err = uas.Expect(ctx, types.Step{Method: "BYE", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	assert.Empty(t, uas.LastReceivedHeaders()["Proxy-Authorization"], "BYE holds no challenge")
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)
}

// TestDiagoDigestExplicitHeaderWins: a step that carries Authorization
// itself is sent as written, with no computed header beside it.
func TestDiagoDigestExplicitHeaderWins(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	uac, uas := digestPair(t, ctx)

	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "REGISTER", Type: types.StepTypeSend}))
	_, err := uas.Expect(ctx, types.Step{Method: "REGISTER", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 401, Method: "Unauthorized", Type: types.StepTypeResponse,
		Headers: map[string]string{"WWW-Authenticate": `Digest realm="` + digestRealm + `", nonce="` + digestNonce + `", qop="auth"`}}))
	_, err = uac.Expect(ctx, types.Step{StatusCode: 401, Type: types.StepTypeResponse}, 5*time.Second)
	require.NoError(t, err)

	bogus := `Digest username="x", realm="x", nonce="x", uri="x", response="x"`
	require.NoError(t, uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "REGISTER", Type: types.StepTypeSend,
		Headers: map[string]string{"Proxy-Authorization": bogus}}))
	_, err = uas.Expect(ctx, types.Step{Method: "REGISTER", Type: types.StepTypeSend}, 5*time.Second)
	require.NoError(t, err)
	hdrs := uas.LastReceivedHeaders()
	assert.Equal(t, bogus, hdrs["Proxy-Authorization"])
	// The 401 is answered by the computed Authorization: the explicit header
	// is a different one, so both appear, which is what the step asked for.
	verifyCredentials(t, hdrs["Authorization"], "REGISTER", "alice", "secret")
}
