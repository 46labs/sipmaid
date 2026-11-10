package endpoint

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/stirshaken"
	"github.com/46labs/sipmaid/pkg/types"
)

// makeSTIRMaterial generates an ECDSA P-256 root CA + leaf cert + key
// and writes PEM files into dir. Returns the file paths the test will
// pass through Participant config.
// makeSTIRMaterial writes a root and a SHAKEN leaf it issued, and returns
// a CRL fetcher serving the root's empty CRL.
func makeSTIRMaterial(t *testing.T, dir string) (certFile, keyFile, caFile string, crl stirshaken.CRLFetcher) {
	t.Helper()

	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen root key: %v", err)
	}
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "sipmaid test STI-CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatalf("create root cert: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen leaf key: %v", err)
	}
	rootCert, _ := x509.ParseCertificate(rootDER)
	policy, _ := x509.ParseOID(stirshaken.SHAKENPolicyArc + ".4")
	leafTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "SHAKEN TEST1"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtraExtensions:       []pkix.Extension{stirshaken.TNAuthListExtension("TEST1")},
		CRLDistributionPoints: []string{"https://test.example/crl"},
		Policies:              []x509.OID{policy},
		BasicConstraintsValid: true,
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, rootCert, &leafKey.PublicKey, rootKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}

	certFile = filepath.Join(dir, "leaf.pem")
	keyFile = filepath.Join(dir, "leaf.key")
	caFile = filepath.Join(dir, "ca.pem")

	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}), 0o600); err != nil {
		t.Fatalf("write leaf cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatalf("marshal leaf key: %v", err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("write leaf key: %v", err)
	}
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}), 0o600); err != nil {
		t.Fatalf("write root cert: %v", err)
	}
	crlDER, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{Number: big.NewInt(1),
		ThisUpdate: time.Now().Add(-time.Minute), NextUpdate: time.Now().Add(time.Hour)}, rootCert, rootKey)
	if err != nil {
		t.Fatalf("create CRL: %v", err)
	}
	list, err := x509.ParseRevocationList(crlDER)
	if err != nil {
		t.Fatalf("parse CRL: %v", err)
	}
	return certFile, keyFile, caFile, func(string) (*x509.RevocationList, error) { return list, nil }
}

// TestDiagoSTIRSignVerify drives a UAC that signs an INVITE Identity
// header against a UAS that verifies it. Confirms end-to-end the
// PASSporT signing path, header insertion, header decoding on receive,
// trust-anchor chain validation, and that the verification result
// surfaces via LastReceivedSTIR.
func TestDiagoSTIRSignVerify(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	certFile, keyFile, caFile, crl := makeSTIRMaterial(t, t.TempDir())

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name:         "UAC",
		Bind:         uacAddr,
		Transport:    "udp",
		STIRCertFile: certFile,
		STIRKeyFile:  keyFile,
		STIRCertURL:  "https://test.example/leaf.pem",
		STIRAttest:   "A",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// Inject the signer's cert before the verifier starts: x5u resolves in
	// memory, and no inbound handler reads the fields while they are written.
	uas := NewDiago("UAS")
	uas.stirChain = uac.stirChain
	uas.stirCertURL = uac.stirCertURL
	uas.stirCRL = crl
	uas.SetTargetResolver(func(name string) string {
		if name == "UAC" {
			return uacAddr
		}
		return ""
	})
	if err := uas.Start(ctx, types.Participant{
		Name:                 "UAS",
		Bind:                 uasAddr,
		Transport:            "udp",
		STIRTrustAnchorsFile: caFile,
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	if err := uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		Headers: map[string]string{"From-User": "+15551234567", "To-User": "+18005551234"},
	}); err != nil {
		t.Fatalf("UAC INVITE: %v", err)
	}

	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	got := uas.LastReceivedSTIR()
	if got == nil {
		t.Fatalf("UAS.LastReceivedSTIR() = nil, want a result")
	}
	if !got.Verified {
		t.Fatalf("UAS.Verified=false; err=%v", got.Error)
	}
	if got.Attest != "A" {
		t.Errorf("Attest = %q, want %q", got.Attest, "A")
	}
	if got.SPC != "TEST1" {
		t.Errorf("SPC = %q, want the signing cert's TEST1", got.SPC)
	}
	// Signed in canonical form (RFC 8224 §8.3).
	if got.OrigTN != "15551234567" {
		t.Errorf("OrigTN = %q, want %q", got.OrigTN, "15551234567")
	}
	if len(got.DestTNs) != 1 || got.DestTNs[0] != "18005551234" {
		t.Errorf("DestTNs = %v, want [18005551234]", got.DestTNs)
	}

	// Tidy up so the deferred Stop doesn't fire on a half-built dialog.
	_ = uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse})
	_, _ = uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 2*time.Second)
	_ = uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend})
}

// TestDiagoSTIRWrongTrustAnchorRejects confirms that a UAS configured
// with a trust anchor that did NOT issue the UAC's leaf cert rejects
// the Identity header: Verified=false with Error set.
func TestDiagoSTIRWrongTrustAnchorRejects(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	signerDir := t.TempDir()
	signerCert, signerKey, _, crl := makeSTIRMaterial(t, signerDir)
	// Different CA — does not chain to signerCert.
	_, _, wrongCA, _ := makeSTIRMaterial(t, t.TempDir())

	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(name string) string {
		if name == "UAS" {
			return uasAddr
		}
		return ""
	})
	if err := uac.Start(ctx, types.Participant{
		Name: "UAC", Bind: uacAddr, Transport: "udp",
		STIRCertFile: signerCert, STIRKeyFile: signerKey,
		STIRCertURL: "https://test.example/leaf.pem", STIRAttest: "B",
	}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()

	// Injected before Start; see TestDiagoSTIRSignVerify.
	uas := NewDiago("UAS")
	uas.stirChain = uac.stirChain
	uas.stirCertURL = uac.stirCertURL
	uas.stirCRL = crl
	uas.SetTargetResolver(func(name string) string { return uacAddr })
	if err := uas.Start(ctx, types.Participant{
		Name: "UAS", Bind: uasAddr, Transport: "udp",
		STIRTrustAnchorsFile: wrongCA,
	}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	if err := uac.Send(ctx, types.Step{
		From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend,
		Headers: map[string]string{"From-User": "+15551234567", "To-User": "+18005551234"},
	}); err != nil {
		t.Fatalf("UAC INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}

	got := uas.LastReceivedSTIR()
	if got == nil {
		t.Fatalf("expected a STIR result, got nil")
	}
	if got.Verified {
		t.Fatalf("expected Verified=false with wrong trust anchor")
	}
	if got.Error == nil {
		t.Errorf("expected an Error explaining the failure")
	}
}

// TestDiagoSTIRSignsRestoredFrom: a re-INVITE carries the dialog's From
// (here an E.164 From-User set only on the INVITE), so its PASSporT must
// sign that origin, not the participant name, and verify at the UAS.
func TestDiagoSTIRSignsRestoredFrom(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	certFile, keyFile, caFile, crl := makeSTIRMaterial(t, t.TempDir())
	uacAddr := freeUDPPort(t)
	uasAddr := freeUDPPort(t)

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return uasAddr })
	if err := uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp",
		STIRCertFile: certFile, STIRKeyFile: keyFile, STIRCertURL: "https://test.example/leaf.pem", STIRAttest: "A"}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()
	// Injected before Start, so no inbound handler reads it mid-write.
	uas := NewDiago("UAS")
	uas.stirChain = uac.stirChain
	uas.stirCertURL = uac.stirCertURL
	uas.stirCRL = crl
	uas.SetTargetResolver(func(string) string { return uacAddr })
	if err := uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp", STIRTrustAnchorsFile: caFile}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	exchange := func(headers map[string]string) {
		t.Helper()
		if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Headers: headers}); err != nil {
			t.Fatalf("INVITE: %v", err)
		}
		if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
			t.Fatalf("UAS expect INVITE: %v", err)
		}
		if got := uas.LastReceivedSTIR(); got == nil || !got.Verified {
			t.Fatalf("UAS STIR = %+v, want verified", got)
		}
		if err := uas.Send(ctx, types.Step{From: "UAS", To: "UAC", StatusCode: 200, Method: "OK", Type: types.StepTypeResponse}); err != nil {
			t.Fatalf("200: %v", err)
		}
		if _, err := uac.Expect(ctx, types.Step{StatusCode: 200, Type: types.StepTypeResponse}, 5*time.Second); err != nil {
			t.Fatalf("UAC expect 200: %v", err)
		}
		if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "ACK", Type: types.StepTypeSend}); err != nil {
			t.Fatalf("ACK: %v", err)
		}
		if _, err := uas.Expect(ctx, types.Step{Method: "ACK", Type: types.StepTypeSend}, 5*time.Second); err != nil {
			t.Fatalf("UAS expect ACK: %v", err)
		}
	}
	exchange(map[string]string{"From-User": "+15551234567", "To-User": "+18005551234"})
	exchange(nil) // the re-INVITE: no override, the dialog's From is signed
}

// TestLoadSTIRAttest: stir_attest is upper-cased once loaded, after {var}
// resolution, and only A, B or C sign (ATIS-1000074 §5.2.3).
func TestLoadSTIRAttest(t *testing.T) {
	t.Parallel()

	certFile, keyFile, _, _ := makeSTIRMaterial(t, t.TempDir())
	for _, tc := range []struct{ in, want, err string }{
		{in: "b", want: "B"},
		{in: "", want: ""},
		{in: "X", err: "A, B or C"},
	} {
		d := NewDiago("UAC")
		err := d.loadSTIRConfig(types.Participant{STIRCertFile: certFile, STIRKeyFile: keyFile,
			STIRCertURL: "https://test.example/leaf.pem", STIRAttest: tc.in})
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("stir_attest %q: err = %v, want %q", tc.in, err, tc.err)
			}
			continue
		}
		if err != nil || d.stirAttest != tc.want {
			t.Fatalf("stir_attest %q: got %q, %v; want %q", tc.in, d.stirAttest, err, tc.want)
		}
	}
}

// TestDiagoSTIRSignsAssertedIdentity: an INVITE with P-Asserted-Identity
// is signed for its number, not From's (ATIS-1000074 §5.2.2), and the far
// end binds it to that header.
func TestDiagoSTIRSignsAssertedIdentity(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	certFile, keyFile, caFile, crl := makeSTIRMaterial(t, t.TempDir())
	uacAddr, uasAddr := freeUDPPort(t), freeUDPPort(t)

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return uasAddr })
	if err := uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp",
		STIRCertFile: certFile, STIRKeyFile: keyFile, STIRCertURL: "https://test.example/leaf.pem", STIRAttest: "A"}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()
	uas := NewDiago("UAS")
	uas.stirChain = uac.stirChain
	uas.stirCertURL = uac.stirCertURL
	uas.stirCRL = crl
	uas.SetTargetResolver(func(string) string { return uacAddr })
	if err := uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp", STIRTrustAnchorsFile: caFile}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Headers: map[string]string{
		"From-User": "anonymous", "To-User": "+18005551234", "P-Asserted-Identity": "<tel:+15551234567>"}}); err != nil {
		t.Fatalf("INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	got := uas.LastReceivedSTIR()
	if got == nil || !got.Verified || got.OrigTN != "15551234567" {
		t.Fatalf("UAS STIR = %+v, want verified for 15551234567", got)
	}
}

// TestDiagoSTIRChecksRevocation: the verifying endpoint asks the leaf's
// CRL (ATIS-1000074 §5.3.1); one it cannot fetch leaves the call
// unverified.
func TestDiagoSTIRChecksRevocation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	certFile, keyFile, caFile, _ := makeSTIRMaterial(t, t.TempDir())
	uacAddr, uasAddr := freeUDPPort(t), freeUDPPort(t)

	uac := NewDiago("UAC")
	uac.SetTargetResolver(func(string) string { return uasAddr })
	if err := uac.Start(ctx, types.Participant{Name: "UAC", Bind: uacAddr, Transport: "udp",
		STIRCertFile: certFile, STIRKeyFile: keyFile, STIRCertURL: "https://test.example/leaf.pem", STIRAttest: "A"}); err != nil {
		t.Fatalf("UAC start: %v", err)
	}
	defer func() { _ = uac.Stop() }()
	uas := NewDiago("UAS")
	uas.stirChain = uac.stirChain
	uas.stirCertURL = uac.stirCertURL
	var asked string
	uas.stirCRL = func(url string) (*x509.RevocationList, error) {
		asked = url
		return nil, errors.New("CRL unreachable")
	}
	uas.SetTargetResolver(func(string) string { return uacAddr })
	if err := uas.Start(ctx, types.Participant{Name: "UAS", Bind: uasAddr, Transport: "udp", STIRTrustAnchorsFile: caFile}); err != nil {
		t.Fatalf("UAS start: %v", err)
	}
	defer func() { _ = uas.Stop() }()

	if err := uac.Send(ctx, types.Step{From: "UAC", To: "UAS", Method: "INVITE", Type: types.StepTypeSend, Headers: map[string]string{
		"From-User": "+15551234567", "To-User": "+18005551234"}}); err != nil {
		t.Fatalf("INVITE: %v", err)
	}
	if _, err := uas.Expect(ctx, types.Step{Method: "INVITE", Type: types.StepTypeSend}, 5*time.Second); err != nil {
		t.Fatalf("UAS expect INVITE: %v", err)
	}
	got := uas.LastReceivedSTIR()
	if got == nil || got.Verified || got.Error == nil || !strings.Contains(got.Error.Error(), "CRL unreachable") {
		t.Fatalf("UAS STIR = %+v, want unverified on the CRL", got)
	}
	if asked != "https://test.example/crl" {
		t.Fatalf("CRL asked of %q, want the leaf's distribution point", asked)
	}
}
