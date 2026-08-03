package endpoint

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/stirshaken"
)

// makeLeaf signs a leaf cert with the supplied root key and serial.
// Returns the leaf cert + its key — caller uses the leaf for either
// signing PASSporTs or hosting at an x5u.
func makeLeaf(t *testing.T, root *x509.Certificate, rootKey *ecdsa.PrivateKey, cn string, serial int64) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen leaf key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(serial),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		UnknownExtKeyUsage:    []asn1.ObjectIdentifier{stirshaken.STIRShakenEKU},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, root, &key.PublicKey, rootKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}
	cert, _ := x509.ParseCertificate(der)
	return cert, key
}

// makeRoot builds a small in-process STI-CA root suitable for chaining
// two distinct leaf certs (one for the signer, one for the verifier's
// own signing cert), both anchored to the same root.
func makeRoot(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen root key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "bidir test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create root: %v", err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return cert, key, pool
}

// TestVerifyFallsThroughToHTTPFetchCert proves that an endpoint that
// already publishes its OWN signing cert (stirCert != nil) does not
// short-circuit verification when a remote caller's x5u points at a
// DIFFERENT URL. The fetcher must fall through to HTTPFetchCert so
// bidirectional STIR works — Finding #4 from the Round 13 codex review.
func TestVerifyFallsThroughToHTTPFetchCert(t *testing.T) {
	root, rootKey, trust := makeRoot(t)

	// Signer A: cert hosted on an httptest server; this is the remote
	// caller whose PASSporT will reach our endpoint.
	signerCert, signerKey := makeLeaf(t, root, rootKey, "SignerA", 2)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: signerCert.Raw})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/pem-certificate-chain")
		_, _ = w.Write(pemBytes)
	}))
	defer ts.Close()
	signerCertURL := ts.URL + "/signer-a.pem"

	// Our endpoint also has its OWN signing cert at a different URL.
	// This is the case that previously broke: a participant configured
	// to both sign and verify would refuse anyone else's cert URL.
	ownCert, _ := makeLeaf(t, root, rootKey, "OwnCert", 3)
	ownCertURL := "https://own.example/own.pem"

	d := NewDiago("UAS-bidir")
	d.stirTrustAnchors = trust
	d.stirCert = ownCert       // we publish our own
	d.stirCertURL = ownCertURL // ... at a different URL than the remote caller

	// Sign a PASSporT with SignerA's key and an x5u pointing at the
	// httptest server (NOT our local URL). Fetcher MUST fall through.
	token, err := stirshaken.Sign(stirshaken.PASSporT{
		Iat:  time.Now().Unix(),
		Orig: stirshaken.OrigIdentity{TN: "+15551234567"},
		Dest: stirshaken.DestIdentity{TN: []string{"+18005551234"}},
	}, signerKey, signerCertURL)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	hdr, err := stirshaken.EncodeIdentityHeader(stirshaken.IdentityHeader{
		Token: token, Info: signerCertURL, Alg: "ES256",
	})
	if err != nil {
		t.Fatalf("encode header: %v", err)
	}

	req := makeINVITE("+15551234567", "+18005551234")
	d.verifyIdentityHeader(d.currentCall, req, hdr)

	got := d.LastReceivedSTIR()
	if got == nil {
		t.Fatalf("LastReceivedSTIR = nil")
	}
	if !got.Verified {
		t.Fatalf("expected Verified=true via HTTPFetchCert fallback; got Verified=false, err=%v", got.Error)
	}
}

// TestVerifyLocalCertFastPathStillWorks confirms the fast path is not
// regressed: when the incoming x5u DOES match the endpoint's own
// stirCertURL, the in-memory cert is used (no network).
func TestVerifyLocalCertFastPathStillWorks(t *testing.T) {
	root, rootKey, trust := makeRoot(t)
	ownCert, ownKey := makeLeaf(t, root, rootKey, "Self", 4)
	const ownURL = "https://localhost/own.pem"

	d := NewDiago("UAS-fastpath")
	d.stirTrustAnchors = trust
	d.stirCert = ownCert
	d.stirCertURL = ownURL

	// Sign with our own cert + URL. The fetcher's fast path should
	// return the in-memory cert without touching the network.
	token, err := stirshaken.Sign(stirshaken.PASSporT{
		Iat:  time.Now().Unix(),
		Orig: stirshaken.OrigIdentity{TN: "+15551234567"},
		Dest: stirshaken.DestIdentity{TN: []string{"+18005551234"}},
	}, ownKey, ownURL)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	hdr, _ := stirshaken.EncodeIdentityHeader(stirshaken.IdentityHeader{
		Token: token, Info: ownURL, Alg: "ES256",
	})

	req := makeINVITE("+15551234567", "+18005551234")
	d.verifyIdentityHeader(d.currentCall, req, hdr)

	got := d.LastReceivedSTIR()
	if got == nil || !got.Verified {
		t.Fatalf("expected fast-path Verified=true, got %+v", got)
	}
}

// TestVerifyHTTPFallbackUnreachableURLFails proves that when the
// remote x5u is unreachable AND does not match our local URL, the
// fetcher correctly surfaces the HTTPFetchCert error (rather than
// silently using the local cert, which would be a security bug).
func TestVerifyHTTPFallbackUnreachableURLFails(t *testing.T) {
	root, rootKey, trust := makeRoot(t)
	ownCert, _ := makeLeaf(t, root, rootKey, "Self", 5)
	_, signerKey := makeLeaf(t, root, rootKey, "SignerA", 6)

	d := NewDiago("UAS-unreachable")
	d.stirTrustAnchors = trust
	d.stirCert = ownCert
	d.stirCertURL = "https://localhost/own.pem"

	// Remote caller's x5u points nowhere reachable. Fetcher should
	// fall through to HTTPFetchCert and surface a fetch error.
	const unreachable = "http://127.0.0.1:1/will-fail.pem"
	token, _ := stirshaken.Sign(stirshaken.PASSporT{
		Iat:  time.Now().Unix(),
		Orig: stirshaken.OrigIdentity{TN: "+15551234567"},
		Dest: stirshaken.DestIdentity{TN: []string{"+18005551234"}},
	}, signerKey, unreachable)
	hdr, _ := stirshaken.EncodeIdentityHeader(stirshaken.IdentityHeader{
		Token: token, Info: unreachable, Alg: "ES256",
	})

	req := makeINVITE("+15551234567", "+18005551234")
	d.verifyIdentityHeader(d.currentCall, req, hdr)

	got := d.LastReceivedSTIR()
	if got == nil {
		t.Fatalf("LastReceivedSTIR = nil")
	}
	if got.Verified {
		t.Fatalf("expected Verified=false on unreachable x5u, got Verified=true (local cert silently used?)")
	}
	if got.Error == nil {
		t.Fatalf("expected an Error explaining the fetch failure")
	}
}
