package stirshaken

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// makeTestSTICA generates a tiny in-process STI-CA: a self-signed root
// + a leaf cert signed by that root, both ECDSA P-256 per RFC 8226. The
// leaf is the "SP" cert that signs PASSporTs.
// shakenLeaf is a leaf template meeting the SHAKEN profile for spc
// (ATIS-1000080 §6.4.1), signed by whatever the caller chooses.
func shakenLeaf(serial int64, spc string) *x509.Certificate {
	policy, _ := x509.ParseOID(SHAKENPolicyArc + ".4")
	return &x509.Certificate{
		SerialNumber:          big.NewInt(serial),
		Subject:               pkix.Name{CommonName: "SHAKEN " + spc},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtraExtensions:       []pkix.Extension{TNAuthListExtension(spc)},
		CRLDistributionPoints: []string{"https://test.example/crl"},
		Policies:              []x509.OID{policy},
		BasicConstraintsValid: true,
	}
}

func makeTestSTICA(t *testing.T) (root *x509.Certificate, leaf *x509.Certificate, leafKey *ecdsa.PrivateKey) {
	t.Helper()

	// Root CA.
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test STI-CA Root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	require.NoError(t, err)
	root, err = x509.ParseCertificate(rootDER)
	require.NoError(t, err)

	// Leaf signed by root.
	leafKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leafTmpl := shakenLeaf(2, "TEST1")
	leafTmpl.NotAfter = time.Now().Add(24 * time.Hour)
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, root, &leafKey.PublicKey, rootKey)
	require.NoError(t, err)
	leaf, err = x509.ParseCertificate(leafDER)
	require.NoError(t, err)

	return root, leaf, leafKey
}

func TestPASSporTRoundtrip(t *testing.T) {
	root, leaf, leafKey := makeTestSTICA(t)
	trust := x509.NewCertPool()
	trust.AddCert(root)

	claims := PASSporT{
		Orig: OrigIdentity{TN: "+15551234567"},
		Dest: DestIdentity{TN: []string{"+18005551234"}},
	}
	tok, err := Sign(claims, leafKey, "https://test.example/cert.pem")
	require.NoError(t, err)
	assert.NotEmpty(t, tok)

	fetcher := testFetch(leaf)

	got, err := Verify(tok, trust, fetcher)
	require.NoError(t, err)
	assert.Equal(t, "15551234567", got.Orig.TN, "signed in canonical form (RFC 8224 §8.3)")
	assert.Equal(t, []string{"18005551234"}, got.Dest.TN)
	assert.NotZero(t, got.Iat) // Sign auto-populates iat
}

func TestPASSporTShakenAttest(t *testing.T) {
	root, leaf, leafKey := makeTestSTICA(t)
	trust := x509.NewCertPool()
	trust.AddCert(root)

	claims := PASSporT{
		Orig:   OrigIdentity{TN: "+15551234567"},
		Dest:   DestIdentity{TN: []string{"+18005551234"}},
		Attest: "A",
		Origid: "ba9e2cdf-7d62-4a3a-9d5b-3d8b3f6c4a12",
	}
	tok, err := Sign(claims, leafKey, "https://test.example/cert.pem")
	require.NoError(t, err)

	fetcher := testFetch(leaf)
	got, err := Verify(tok, trust, fetcher)
	require.NoError(t, err)
	assert.Equal(t, "A", got.Attest)
	assert.Equal(t, "ba9e2cdf-7d62-4a3a-9d5b-3d8b3f6c4a12", got.Origid)
}

func TestPASSporTWrongCAFails(t *testing.T) {
	// Sign with one CA; verify against a DIFFERENT trust root.
	_, leaf, leafKey := makeTestSTICA(t)
	otherRoot, _, _ := makeTestSTICA(t)
	wrongTrust := x509.NewCertPool()
	wrongTrust.AddCert(otherRoot)

	tok, err := Sign(PASSporT{
		Orig: OrigIdentity{TN: "+15551234567"},
		Dest: DestIdentity{TN: []string{"+18005551234"}},
	}, leafKey, "https://test.example/cert.pem")
	require.NoError(t, err)

	fetcher := testFetch(leaf)
	_, err = Verify(tok, wrongTrust, fetcher)
	assert.Error(t, err, "Verify must reject a cert not chained to the supplied trust roots")
}

// TestVerifyThroughIntermediate: a leaf issued by an intermediate CA
// verifies when the x5u chain carries the intermediate (ATIS-1000080),
// and fails without it. The leaf carries no EKU: STIR defines none.
func TestVerifyThroughIntermediate(t *testing.T) {
	newCert := func(tmpl, parent *x509.Certificate, pub, signer any) *x509.Certificate {
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, signer)
		require.NoError(t, err)
		cert, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		return cert
	}
	ca := func(serial int64, name string) *x509.Certificate {
		return &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true}
	}
	rootKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	root := newCert(ca(1, "STI root"), ca(1, "STI root"), &rootKey.PublicKey, rootKey)
	interKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	inter := newCert(ca(2, "STI intermediate"), root, &interKey.PublicKey, rootKey)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := newCert(&x509.Certificate{SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "SP leaf"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature}, inter, &leafKey.PublicKey, interKey)

	trust := x509.NewCertPool()
	trust.AddCert(root)
	tok, err := Sign(PASSporT{Orig: OrigIdentity{TN: "+15551234567"}, Dest: DestIdentity{TN: []string{"+18005551234"}}},
		leafKey, "https://test.example/cert.pem")
	require.NoError(t, err)

	_, err = Verify(tok, trust, testFetch(leaf, inter))
	require.NoError(t, err, "verified through the intermediate")
	_, err = Verify(tok, trust, testFetch(leaf))
	require.ErrorContains(t, err, "cert chain validation", "no intermediate, no chain")
}

// TestVerifyIntermediateTNAuthList: a CA's TNAuthList bounds the leaf's
// SPC (RFC 8226 §9).
func TestVerifyIntermediateTNAuthList(t *testing.T) {
	newCert := func(tmpl, parent *x509.Certificate, pub, signer any) *x509.Certificate {
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, signer)
		require.NoError(t, err)
		cert, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		return cert
	}
	rootKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rootTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "STI root"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true}
	root := newCert(rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	trust := x509.NewCertPool()
	trust.AddCert(root)
	claims := PASSporT{Orig: OrigIdentity{TN: "15551234567"}, Dest: DestIdentity{TN: []string{"18005551234"}}, Attest: "A"}

	tn, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 2, IsCompound: true, Bytes: []byte{0x16, 0x02, '1', '5'}})
	require.NoError(t, err)
	rangeBody, err := asn1.Marshal(struct {
		Start string `asn1:"ia5"`
		Count int
	}{"15550000000", 100})
	require.NoError(t, err)
	rng, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 1, IsCompound: true, Bytes: rangeBody})
	require.NoError(t, err)
	unknown, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 3, IsCompound: true, Bytes: []byte{0x16, 0x01, '1'}})
	require.NoError(t, err)
	tnAuth := func(critical bool, entries ...[]byte) pkix.Extension {
		v, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSequence, IsCompound: true, Bytes: slices.Concat(entries...)})
		require.NoError(t, err)
		return pkix.Extension{Id: OIDTNAuthList, Critical: critical, Value: v}
	}
	spc := func(code string) []byte {
		var entries []asn1.RawValue
		_, err := asn1.Unmarshal(TNAuthListExtension(code).Value, &entries)
		require.NoError(t, err)
		return entries[0].FullBytes
	}
	interKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	inter := func(serial int64, ext pkix.Extension) *x509.Certificate {
		return newCert(&x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "STI-CA"},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtraExtensions: []pkix.Extension{ext},
			KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true}, root, &interKey.PublicKey, rootKey)
	}
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := newCert(shakenLeaf(3, "709J"), inter(9, tnAuth(true, spc("709J"))), &leafKey.PublicKey, interKey)
	tok, err := Sign(claims, leafKey, "https://test.example/cert.pem")
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		inter []*x509.Certificate
		err   string
	}{
		{name: "the CA's list holds the leaf's SPC", inter: []*x509.Certificate{inter(2, tnAuth(true, spc("709J")))}},
		{name: "the CA's list leaves it out", inter: []*x509.Certificate{inter(2, tnAuth(true, spc("123A")))}, err: "outside CA"},
		{name: "a CA's critical list may name TNs and ranges besides", inter: []*x509.Certificate{inter(2, tnAuth(true, tn, rng, spc("709J")))}},
		{name: "an unknown entry is malformed", inter: []*x509.Certificate{inter(2, tnAuth(false, unknown, spc("709J")))}, err: "entry [3]"},
		{name: "an empty critical list stays unhandled", inter: []*x509.Certificate{inter(2, tnAuth(true))}, err: "unhandled critical extension"},
		{name: "another verified path whose CA holds it", inter: []*x509.Certificate{inter(2, tnAuth(true, spc("123A"))), inter(4, tnAuth(true, spc("709J")))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Verify(tok, trust, testFetch(append([]*x509.Certificate{leaf}, tc.inter...)...))
			if tc.err == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.err)
		})
	}
}

func TestPASSporTTamperedSignatureFails(t *testing.T) {
	root, leaf, leafKey := makeTestSTICA(t)
	trust := x509.NewCertPool()
	trust.AddCert(root)

	tok, err := Sign(PASSporT{
		Orig: OrigIdentity{TN: "+15551234567"},
		Dest: DestIdentity{TN: []string{"+18005551234"}},
	}, leafKey, "https://test.example/cert.pem")
	require.NoError(t, err)
	// Replace a signature char with one guaranteed to differ. A fixed "AA"
	// overwrite was a no-op when the signature already ended in "AA" (~1/256).
	sigStart := strings.LastIndex(tok, ".") + 1
	require.Less(t, sigStart, len(tok), "token must have a signature segment")
	repl := byte('A')
	if tok[sigStart] == repl {
		repl = 'B'
	}
	tampered := tok[:sigStart] + string(repl) + tok[sigStart+1:]
	require.NotEqual(t, tok, tampered, "tamper must actually change the token")

	fetcher := testFetch(leaf)
	_, err = Verify(tampered, trust, fetcher)
	assert.Error(t, err, "Verify must reject a tampered signature")
}

func TestIdentityHeaderRoundtrip(t *testing.T) {
	h := IdentityHeader{
		Token: "eyJhbGciOiJFUzI1NiJ9.eyJpYXQiOjE3MzAwMDAwMDB9.sig",
		Info:  "https://example.test/cert.pem",
		Alg:   "ES256",
		Ppt:   "shaken",
	}
	encoded, err := EncodeIdentityHeader(h)
	require.NoError(t, err)
	assert.Equal(t,
		"eyJhbGciOiJFUzI1NiJ9.eyJpYXQiOjE3MzAwMDAwMDB9.sig;info=<https://example.test/cert.pem>;alg=ES256;ppt=shaken",
		encoded,
	)

	decoded, err := DecodeIdentityHeader(encoded)
	require.NoError(t, err)
	assert.Equal(t, h, decoded)
}

// TestPASSporTWireShapeRFC8225 pins the asymmetric orig/dest shape on
// the wire: orig.tn MUST be a JSON string and dest.tn MUST be a JSON
// array (RFC 8225 §5.2.1 vs §5.2.2). Verifies the JWT payload directly
// rather than the parsed Go struct, since the Go struct types could
// drift back and still serialize correctly until something else broke.
func TestPASSporTWireShapeRFC8225(t *testing.T) {
	_, _, leafKey := makeTestSTICA(t)
	tok, err := Sign(PASSporT{
		Orig: OrigIdentity{TN: "+15551234567"},
		Dest: DestIdentity{TN: []string{"+18005551234", "+18005552222"}},
	}, leafKey, "https://test.example/cert.pem")
	require.NoError(t, err)

	parts := strings.Split(tok, ".")
	require.Len(t, parts, 3, "compact JWT must have header.payload.signature")
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)

	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(payload, &raw))

	var orig map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw["orig"], &orig))
	// orig.tn is a JSON string. Quoted "..." starts with '"' (0x22).
	require.NotEmpty(t, orig["tn"])
	assert.Equal(t, byte('"'), orig["tn"][0], "RFC 8225 §5.2.1: orig.tn must be a JSON string")

	var dest map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw["dest"], &dest))
	// dest.tn is a JSON array. Arrays start with '[' (0x5B).
	require.NotEmpty(t, dest["tn"])
	assert.Equal(t, byte('['), dest["tn"][0], "RFC 8225 §5.2.2: dest.tn must be a JSON array")

	var destTNs []string
	require.NoError(t, json.Unmarshal(dest["tn"], &destTNs))
	assert.Equal(t, []string{"18005551234", "18005552222"}, destTNs)
}

// TestPASSporTCanonicalClaims: the claims are serialized with sorted keys
// (RFC 8225 §9), and a SHAKEN PASSporT gets an origid.
func TestPASSporTCanonicalClaims(t *testing.T) {
	_, _, leafKey := makeTestSTICA(t)
	tok, err := Sign(PASSporT{
		Orig:   OrigIdentity{TN: "+1 (555) 123-4567"},
		Dest:   DestIdentity{TN: []string{"+18005551234"}},
		Attest: "A",
		Iat:    1700000000,
	}, leafKey, "https://test.example/cert.pem")
	require.NoError(t, err)
	payload, err := base64.RawURLEncoding.DecodeString(strings.Split(tok, ".")[1])
	require.NoError(t, err)

	var claims PASSporT
	require.NoError(t, json.Unmarshal(payload, &claims))
	_, err = uuid.Parse(claims.Origid)
	require.NoError(t, err, "origid is a UUID")
	want := `{"attest":"A","dest":{"tn":["18005551234"]},"iat":1700000000,"orig":{"tn":"15551234567"},"origid":"` + claims.Origid + `"}`
	assert.Equal(t, want, string(payload))
}

func TestCanonicalTN(t *testing.T) {
	for in, want := range map[string]string{
		"+15551234567":      "15551234567",
		"15551234567":       "15551234567",
		"+1 (555) 123-4567": "15551234567",
		"+1.555.123.4567":   "15551234567",
		"*67#":              "*67#",
		"1+5551234567":      "1+5551234567",
	} {
		assert.Equal(t, want, CanonicalTN(in), in)
	}
}

func TestValidateFreshness(t *testing.T) {
	now := time.Now().Unix()
	t.Run("fresh", func(t *testing.T) {
		require.NoError(t, ValidateFreshness(&PASSporT{Iat: now}, 60*time.Second))
	})
	t.Run("expired", func(t *testing.T) {
		require.Error(t, ValidateFreshness(&PASSporT{Iat: now - 120}, 60*time.Second))
	})
	t.Run("future", func(t *testing.T) {
		require.Error(t, ValidateFreshness(&PASSporT{Iat: now + 120}, 60*time.Second))
	})
}

// TestVerifySHAKENClaims: a ppt=shaken PASSporT needs attest A, B or C and
// an origid (ATIS-1000074 §5.2.3).
// testFetch serves chain at the URL the tests sign with.
func testFetch(chain ...*x509.Certificate) Fetcher {
	return FileFetchCert(map[string][]*x509.Certificate{"https://test.example/cert.pem": chain})
}

func TestVerifySHAKENClaims(t *testing.T) {
	root, leaf, leafKey := makeTestSTICA(t)
	trust := x509.NewCertPool()
	trust.AddCert(root)
	fetcher := testFetch(leaf)
	sign := func(claims PASSporT) string {
		claims.Iat = time.Now().Unix()
		tok := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
		tok.Header["x5u"], tok.Header["typ"], tok.Header["ppt"] = "https://test.example/cert.pem", "passport", "shaken"
		s, err := tok.SignedString(leafKey)
		require.NoError(t, err)
		return s
	}
	orig, dest := OrigIdentity{TN: "15551234567"}, DestIdentity{TN: []string{"18005551234"}}
	for _, tc := range []struct {
		name   string
		claims PASSporT
		err    string
	}{
		{"complete", PASSporT{Orig: orig, Dest: dest, Attest: "B", Origid: uuid.NewString()}, ""},
		{"no origid", PASSporT{Orig: orig, Dest: dest, Attest: "A"}, "no origid"},
		{"no attest", PASSporT{Orig: orig, Dest: dest, Origid: uuid.NewString()}, `attest=""`},
		{"bad attest", PASSporT{Orig: orig, Dest: dest, Attest: "D", Origid: uuid.NewString()}, `attest="D"`},
		{"origid not a UUID", PASSporT{Orig: orig, Dest: dest, Attest: "A", Origid: "invalid"}, "not a UUID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Verify(sign(tc.claims), trust, fetcher)
			if tc.err == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.err)
		})
	}
}

// TestVerifySHAKENNeedsTNAuthList: a SHAKEN PASSporT verifies only from a
// leaf naming its SPC, which the result reports; plain RFC 8224 needs none.
func TestVerifySHAKENNeedsTNAuthList(t *testing.T) {
	root, leaf, leafKey := makeTestSTICA(t)
	trust := x509.NewCertPool()
	trust.AddCert(root)
	shaken := PASSporT{Orig: OrigIdentity{TN: "15551234567"}, Dest: DestIdentity{TN: []string{"18005551234"}}, Attest: "A"}
	tok, err := Sign(shaken, leafKey, "https://test.example/cert.pem")
	require.NoError(t, err)
	v, err := Verify(tok, trust, testFetch(leaf))
	require.NoError(t, err)
	assert.Equal(t, "TEST1", v.SPC)
	assert.Equal(t, leaf.Raw, v.Leaf.Raw)

	bare := *leaf
	bare.Extensions = nil
	_, err = Verify(tok, trust, testFetch(&bare))
	require.ErrorContains(t, err, "no TNAuthList")

	plain, err := Sign(PASSporT{Orig: shaken.Orig, Dest: shaken.Dest}, leafKey, "https://test.example/cert.pem")
	require.NoError(t, err)
	v, err = Verify(plain, trust, testFetch(&bare))
	require.NoError(t, err, "plain RFC 8224 has no SHAKEN profile")
	assert.Empty(t, v.SPC)
}

// TestVerifyCriticalTNAuthList: a leaf marking TNAuthList critical (RFC
// 8226 allows it) verifies; another unknown critical extension does not.
func TestVerifyCriticalTNAuthList(t *testing.T) {
	rootKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rootTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "STI root"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	require.NoError(t, err)
	root, _ := x509.ParseCertificate(rootDER)
	trust := x509.NewCertPool()
	trust.AddCert(root)

	leafWith := func(exts ...pkix.Extension) (*x509.Certificate, *ecdsa.PrivateKey) {
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := shakenLeaf(2, "709J")
		tmpl.ExtraExtensions = exts
		der, err := x509.CreateCertificate(rand.Reader, tmpl, root, &key.PublicKey, rootKey)
		require.NoError(t, err)
		leaf, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		return leaf, key
	}
	critical := TNAuthListExtension("709J")
	critical.Critical = true
	claims := PASSporT{Orig: OrigIdentity{TN: "15551234567"}, Dest: DestIdentity{TN: []string{"18005551234"}}, Attest: "A"}

	leaf, key := leafWith(critical)
	tok, err := Sign(claims, key, "https://test.example/cert.pem")
	require.NoError(t, err)
	v, err := Verify(tok, trust, testFetch(leaf))
	require.NoError(t, err)
	assert.Equal(t, "709J", v.SPC)

	malformed := pkix.Extension{Id: OIDTNAuthList, Critical: true, Value: []byte{0x30, 0x03, 0x04, 0x01, 0x00}}
	leaf, key = leafWith(malformed)
	plain, err := Sign(PASSporT{Orig: claims.Orig, Dest: claims.Dest}, key, "https://test.example/cert.pem")
	require.NoError(t, err)
	_, err = Verify(plain, trust, testFetch(leaf))
	require.ErrorContains(t, err, "unhandled critical extension", "a malformed critical TNAuthList stays unhandled")

	tnValue, err := asn1.Marshal([]asn1.RawValue{{Class: asn1.ClassContextSpecific, Tag: 2, IsCompound: true, Bytes: []byte{0x16, 0x02, '1', '5'}}})
	require.NoError(t, err)
	leaf, key = leafWith(pkix.Extension{Id: OIDTNAuthList, Critical: true, Value: tnValue})
	plain, err = Sign(PASSporT{Orig: claims.Orig, Dest: claims.Dest}, key, "https://test.example/cert.pem")
	require.NoError(t, err)
	_, err = Verify(plain, trust, testFetch(leaf))
	require.ErrorContains(t, err, "unhandled critical extension", "TN authority is not evaluated, so a critical TN list stays unhandled")

	other := pkix.Extension{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 1}, Critical: true, Value: []byte{0x05, 0x00}}
	leaf, key = leafWith(critical, other)
	tok, err = Sign(claims, key, "https://test.example/cert.pem")
	require.NoError(t, err)
	_, err = Verify(tok, trust, testFetch(leaf))
	require.ErrorContains(t, err, "unhandled critical extension")
}
