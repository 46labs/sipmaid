package endpoint

import (
	"crypto/ecdsa"
	"crypto/x509"
	"strings"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/stirshaken"
)

// signTokenWithX5U builds a complete compact JWT whose protected
// header contains an explicit x5u URL. Used to drive the SIP/JWT
// header cross-check on the verifier path.
func signTokenWithX5U(t *testing.T, leafKey *ecdsa.PrivateKey, x5u string, origTN string, destTNs []string) string {
	t.Helper()
	tok, err := stirshaken.Sign(stirshaken.PASSporT{
		Iat:  time.Now().Unix(),
		Orig: stirshaken.OrigIdentity{TN: origTN},
		Dest: stirshaken.DestIdentity{TN: destTNs},
	}, leafKey, x5u)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return tok
}

// TestSIPJWTHeaderCrossCheck enforces RFC 8224 §5: the verifier must
// reject Identity headers whose SIP-level info= URL does not match the
// JWT-level x5u, and whose SIP-level alg disagrees with the JWT alg.
// Without these checks, a malicious sender could publish a benign URL
// in SIP while pointing the JWT at a different cert.
func TestSIPJWTHeaderCrossCheck(t *testing.T) {
	t.Parallel()

	leaf, leafKey, trust := makeSTIROnPath(t)
	const certURL = "https://test.example/leaf.pem"

	mkEndpoint := func() *Diago {
		d := NewDiago("UAS-crosscheck")
		d.stirTrustAnchors = trust
		d.stirChain = []*x509.Certificate{leaf}
		d.stirCertURL = certURL
		return d
	}

	const origTN = "+15551234567"
	destTNs := []string{"+18005551234"}

	t.Run("matching info= and x5u passes", func(t *testing.T) {
		d := mkEndpoint()
		tok := signTokenWithX5U(t, leafKey, certURL, origTN, destTNs)
		hdr, _ := stirshaken.EncodeIdentityHeader(stirshaken.IdentityHeader{Token: tok, Info: certURL, Alg: "ES256"})
		d.verifyIdentityHeader(d.currentCall, makeINVITE(origTN, destTNs[0]), hdr)
		got := d.LastReceivedSTIR()
		if got == nil || !got.Verified {
			t.Fatalf("expected Verified=true, got %+v", got)
		}
	})

	t.Run("JWT carries ppt=shaken but SIP omits ppt — REJECT (RFC 8224 §4.1)", func(t *testing.T) {
		d := mkEndpoint()
		// Sign a SHAKEN PASSporT (Attest=A causes Sign to set
		// ppt=shaken in the JWT protected header).
		tok, err := stirshaken.Sign(stirshaken.PASSporT{
			Iat:    time.Now().Unix(),
			Orig:   stirshaken.OrigIdentity{TN: origTN},
			Dest:   stirshaken.DestIdentity{TN: destTNs},
			Attest: "A",
		}, leafKey, certURL)
		if err != nil {
			t.Fatalf("sign: %v", err)
		}
		// Build an Identity header that does NOT carry ppt=shaken —
		// the wire layer fails to advertise the extension the JWT is
		// using. RFC 8224 §4.1 requires consistency on both sides.
		hdr, _ := stirshaken.EncodeIdentityHeader(stirshaken.IdentityHeader{
			Token: tok, Info: certURL, Alg: "ES256", // Ppt intentionally empty
		})
		d.verifyIdentityHeader(d.currentCall, makeINVITE(origTN, destTNs[0]), hdr)
		got := d.LastReceivedSTIR()
		if got == nil {
			t.Fatalf("LastReceivedSTIR = nil")
		}
		if got.Verified {
			t.Fatalf("expected Verified=false when JWT ppt is set but SIP ppt is absent")
		}
		if !strings.Contains(got.Error.Error(), "ppt=") {
			t.Errorf("error must mention ppt=, got: %v", got.Error)
		}
	})

	t.Run("SIP info= mismatches JWT x5u — REJECT", func(t *testing.T) {
		d := mkEndpoint()
		// JWT is signed with one URL; SIP-header info= advertises another.
		tok := signTokenWithX5U(t, leafKey, certURL, origTN, destTNs)
		hdr, _ := stirshaken.EncodeIdentityHeader(stirshaken.IdentityHeader{
			Token: tok,
			Info:  "https://different.example/wrong.pem",
			Alg:   "ES256",
		})
		d.verifyIdentityHeader(d.currentCall, makeINVITE(origTN, destTNs[0]), hdr)
		got := d.LastReceivedSTIR()
		if got == nil {
			t.Fatalf("LastReceivedSTIR = nil")
		}
		if got.Verified {
			t.Fatalf("expected Verified=false on info/x5u mismatch")
		}
		if !strings.Contains(got.Error.Error(), "info=") || !strings.Contains(got.Error.Error(), "x5u") {
			t.Errorf("error must mention info=/x5u, got: %v", got.Error)
		}
	})
}

// TestDecodeIdentityHeaderTightens locks in the RFC 8224 §4.1 contract
// changes introduced for Finding #6: info= is mandatory, alg must be
// ES256 if present, ppt must be "shaken" if present, malformed params
// (no '=') are rejected outright instead of silently dropped.
func TestDecodeIdentityHeaderTightens(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		raw       string
		wantErr   string // substring; empty means no error expected
		wantInfo  string
		wantAlg   string
		wantPpt   string
		wantToken string
	}{
		{
			name:    "bare token (no params) — REJECT (info= mandatory)",
			raw:     "eyJhbGciOiJFUzI1NiJ9.eyJpYXQiOjB9.sig",
			wantErr: "info=",
		},
		{
			name:    "missing info= — REJECT",
			raw:     "tok.payload.sig;alg=ES256",
			wantErr: "info=",
		},
		{
			name:    "alg not ES256 — REJECT",
			raw:     "tok.payload.sig;info=<https://test.example/leaf.pem>;alg=RS256",
			wantErr: "alg=",
		},
		{
			name:    "ppt other than 'shaken' — REJECT",
			raw:     "tok.payload.sig;info=<https://test.example/leaf.pem>;alg=ES256;ppt=other",
			wantErr: "ppt=",
		},
		{
			name:    "malformed parameter without '=' — REJECT",
			raw:     "tok.payload.sig;info=<https://test.example/leaf.pem>;bogus",
			wantErr: "malformed",
		},
		{
			name:      "valid full header — ACCEPT",
			raw:       "tok.payload.sig;info=<https://test.example/leaf.pem>;alg=ES256;ppt=shaken",
			wantInfo:  "https://test.example/leaf.pem",
			wantAlg:   "ES256",
			wantPpt:   "shaken",
			wantToken: "tok.payload.sig",
		},
		{
			name:      "valid header without ppt — ACCEPT",
			raw:       "tok.payload.sig;info=<https://test.example/leaf.pem>;alg=ES256",
			wantInfo:  "https://test.example/leaf.pem",
			wantAlg:   "ES256",
			wantToken: "tok.payload.sig",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := stirshaken.DecodeIdentityHeader(tc.raw)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("want error containing %q, got nil", tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error %q does not contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Token != tc.wantToken {
				t.Errorf("Token = %q, want %q", got.Token, tc.wantToken)
			}
			if got.Info != tc.wantInfo {
				t.Errorf("Info = %q, want %q", got.Info, tc.wantInfo)
			}
			if got.Alg != tc.wantAlg {
				t.Errorf("Alg = %q, want %q", got.Alg, tc.wantAlg)
			}
			if got.Ppt != tc.wantPpt {
				t.Errorf("Ppt = %q, want %q", got.Ppt, tc.wantPpt)
			}
		})
	}
}
