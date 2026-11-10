package endpoint

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/stirshaken"
)

// makeSTIROnPath generates an in-process root + leaf and returns the
// leaf cert, leaf key, and a populated *x509.CertPool of the root.
// The returned material is plumbed directly onto a Diago endpoint to
// drive verifyIdentityHeader without standing up sipgo servers.
func makeSTIROnPath(t *testing.T) (leaf *x509.Certificate, leafKey *ecdsa.PrivateKey, trust *x509.CertPool) {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen root key: %v", err)
	}
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "stir freshness test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatalf("create root cert: %v", err)
	}
	rootCert, _ := x509.ParseCertificate(rootDER)

	leafKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen leaf key: %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "stir freshness test SP"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtraExtensions:       []pkix.Extension{stirshaken.TNAuthListExtension("TEST1")},
		BasicConstraintsValid: true,
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, rootCert, &leafKey.PublicKey, rootKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}
	leaf, _ = x509.ParseCertificate(leafDER)

	trust = x509.NewCertPool()
	trust.AddCert(rootCert)
	return leaf, leafKey, trust
}

// TestVerifyIdentityHeaderFreshness exercises the freshness check on
// the actual Diago.verifyIdentityHeader path. RFC 8224 §5.4 requires
// the verifier to reject PASSporTs whose iat is too old; we drive a
// stale-iat token through verifyIdentityHeader and confirm Verified is
// false with Error referencing "freshness".
func TestVerifyIdentityHeaderFreshness(t *testing.T) {
	t.Parallel()

	leaf, leafKey, trust := makeSTIROnPath(t)
	const certURL = "https://test.example/leaf.pem"

	mkEndpoint := func(name string) *Diago {
		d := NewDiago(name)
		d.stirTrustAnchors = trust
		d.stirChain = []*x509.Certificate{leaf}
		d.stirCertURL = certURL
		return d
	}

	signWithIat := func(t *testing.T, origTN string, destTNs []string, iat int64) string {
		t.Helper()
		token, err := stirshaken.Sign(stirshaken.PASSporT{
			Iat:  iat,
			Orig: stirshaken.OrigIdentity{TN: origTN},
			Dest: stirshaken.DestIdentity{TN: destTNs},
		}, leafKey, certURL)
		if err != nil {
			t.Fatalf("sign: %v", err)
		}
		header, err := stirshaken.EncodeIdentityHeader(stirshaken.IdentityHeader{
			Token: token, Info: certURL, Alg: "ES256",
		})
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		return header
	}

	t.Run("fresh PASSporT passes the freshness gate", func(t *testing.T) {
		d := mkEndpoint("UAS-fresh")
		hdr := signWithIat(t, "+15551234567", []string{"+18005551234"}, time.Now().Unix())
		req := makeINVITE("+15551234567", "+18005551234")
		d.verifyIdentityHeader(d.currentCall, req, hdr)
		got := d.LastReceivedSTIR()
		if got == nil {
			t.Fatalf("LastReceivedSTIR = nil")
		}
		if !got.Verified {
			t.Fatalf("Verified=false; err=%v", got.Error)
		}
	})

	t.Run("stale PASSporT (5 min old) rejected by freshness gate", func(t *testing.T) {
		d := mkEndpoint("UAS-stale")
		staleIat := time.Now().Add(-5 * time.Minute).Unix()
		hdr := signWithIat(t, "+15551234567", []string{"+18005551234"}, staleIat)
		req := makeINVITE("+15551234567", "+18005551234")
		d.verifyIdentityHeader(d.currentCall, req, hdr)
		got := d.LastReceivedSTIR()
		if got == nil {
			t.Fatalf("LastReceivedSTIR = nil")
		}
		if got.Verified {
			t.Fatalf("expected Verified=false on stale iat, got true")
		}
		if got.Error == nil {
			t.Fatalf("expected an Error on stale iat")
		}
		if !strings.Contains(got.Error.Error(), "freshness") {
			t.Errorf("expected error mentioning 'freshness', got %q", got.Error)
		}
		// Claims should still be staged on the result even though the
		// PASSporT was rejected.
		if got.OrigTN != "15551234567" { // signed in canonical form
			t.Errorf("OrigTN = %q, want claims staged before rejection", got.OrigTN)
		}
	})

	t.Run("future-dated PASSporT rejected by freshness gate", func(t *testing.T) {
		d := mkEndpoint("UAS-future")
		futureIat := time.Now().Add(5 * time.Minute).Unix()
		hdr := signWithIat(t, "+15551234567", []string{"+18005551234"}, futureIat)
		req := makeINVITE("+15551234567", "+18005551234")
		d.verifyIdentityHeader(d.currentCall, req, hdr)
		got := d.LastReceivedSTIR()
		if got == nil || got.Verified || got.Error == nil {
			t.Fatalf("expected Verified=false with Error on future iat, got %+v", got)
		}
		if !strings.Contains(got.Error.Error(), "freshness") {
			t.Errorf("expected 'freshness' in error, got %q", got.Error)
		}
	})
}
