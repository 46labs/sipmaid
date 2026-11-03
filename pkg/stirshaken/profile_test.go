package stirshaken

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCheckProfile: the SHAKEN leaf profile of ATIS-1000080 §6.4.1.
func TestCheckProfile(t *testing.T) {
	parse := func(edit func(*x509.Certificate)) *x509.Certificate {
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := shakenLeaf(2, "709J")
		edit(tmpl)
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		require.NoError(t, err)
		cert, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		return cert
	}
	other, _ := x509.ParseOID("2.16.840.1.114569.2.1")
	shaken, _ := x509.ParseOID(SHAKENPolicyArc + ".3")
	shaken4, _ := x509.ParseOID(SHAKENPolicyArc + ".4")
	for _, tc := range []struct {
		name string
		edit func(*x509.Certificate)
		err  string
	}{
		{name: "compliant", edit: func(*x509.Certificate) {}},
		{name: "another CP version", edit: func(c *x509.Certificate) { c.Policies = []x509.OID{shaken} }},
		{name: "CN with more around it", edit: func(c *x509.Certificate) { c.Subject.CommonName = "SHAKEN 709J A" }},
		{name: "no digitalSignature", edit: func(c *x509.Certificate) { c.KeyUsage = x509.KeyUsageCertSign }, err: "digitalSignature"},
		{name: "digitalSignature and more", edit: func(c *x509.Certificate) { c.KeyUsage |= x509.KeyUsageCRLSign }, err: "digitalSignature alone"},
		{name: "no CRL DP", edit: func(c *x509.Certificate) { c.CRLDistributionPoints = nil }, err: "CRL Distribution Points"},
		{name: "no policy", edit: func(c *x509.Certificate) { c.Policies = nil }, err: "Certificate Policies"},
		{name: "not a SHAKEN policy", edit: func(c *x509.Certificate) { c.Policies = []x509.OID{other} }, err: "Certificate Policies"},
		{name: "two policies", edit: func(c *x509.Certificate) { c.Policies = []x509.OID{shaken, shaken4} }, err: "Certificate Policies"},
		{name: "SPC with a longer token", edit: func(c *x509.Certificate) { c.Subject.CommonName = "SHAKEN 709J0" }, err: `"SHAKEN 709J"`},
		{name: "SHAKEN inside another word", edit: func(c *x509.Certificate) { c.Subject.CommonName = "NOTSHAKEN 709J" }, err: `"SHAKEN 709J"`},
		{name: "company name in the CN", edit: func(c *x509.Certificate) { c.Subject.CommonName = "SHAKEN Current Calls, LLC 709J" }, err: `"SHAKEN 709J"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkProfile(parse(tc.edit), "709J")
			if tc.err == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.err)
		})
	}
}

// pki is a root, an intermediate it issued, and a SHAKEN leaf the
// intermediate issued, for revocation tests.
type pki struct {
	root, inter, leaf *x509.Certificate
	rootKey, interKey *ecdsa.PrivateKey
}

func newPKI(t *testing.T) pki {
	issue := func(tmpl, parent *x509.Certificate, pub *ecdsa.PublicKey, signer *ecdsa.PrivateKey) *x509.Certificate {
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, signer)
		require.NoError(t, err)
		cert, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		return cert
	}
	ca := func(serial int64, name string) *x509.Certificate {
		return &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, BasicConstraintsValid: true, IsCA: true}
	}
	var p pki
	p.rootKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p.root = issue(ca(1, "STI-PA root"), ca(1, "STI-PA root"), &p.rootKey.PublicKey, p.rootKey)
	p.interKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p.inter = issue(ca(2, "STI-CA"), p.root, &p.interKey.PublicKey, p.rootKey)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p.leaf = issue(shakenLeaf(3, "709J"), p.inter, &leafKey.PublicKey, p.interKey)
	return p
}

// crl is a CRL the issuer signs, revoking entries, current until next.
func crl(t *testing.T, issuer *x509.Certificate, key *ecdsa.PrivateKey, next time.Time, entries ...x509.RevocationListEntry) *x509.RevocationList {
	der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{Number: big.NewInt(1),
		ThisUpdate: time.Now().Add(-time.Minute), NextUpdate: next, RevokedCertificateEntries: entries}, issuer, key)
	require.NoError(t, err)
	list, err := x509.ParseRevocationList(der)
	require.NoError(t, err)
	return list
}

// rawTLV encodes a tagged value around inner.
func rawTLV(t *testing.T, class, tag int, compound bool, inner []byte) []byte {
	b, err := asn1.Marshal(asn1.RawValue{Class: class, Tag: tag, IsCompound: compound, Bytes: inner})
	require.NoError(t, err)
	return b
}

// indirectLeaf is a SHAKEN leaf the intermediate issued whose distribution
// point names the root as cRLIssuer, as an STI-PA's indirect CRL is named.
func indirectLeaf(t *testing.T, p pki) *x509.Certificate {
	return dpLeaf(t, p, rawTLV(t, asn1.ClassContextSpecific, 2, true, rawTLV(t, asn1.ClassContextSpecific, 4, true, p.root.RawSubject)))
}

// dpLeaf is a SHAKEN leaf the intermediate issued whose distribution point
// carries fields after its name.
func dpLeaf(t *testing.T, p pki, fields []byte) *x509.Certificate {
	uri := rawTLV(t, asn1.ClassContextSpecific, 6, false, []byte("https://test.example/crl"))
	point := slices.Concat(rawTLV(t, asn1.ClassContextSpecific, 0, true, rawTLV(t, asn1.ClassContextSpecific, 0, true, uri)), fields)
	tmpl := shakenLeaf(4, "709J")
	tmpl.CRLDistributionPoints = nil
	tmpl.ExtraExtensions = append(tmpl.ExtraExtensions, pkix.Extension{Id: oidCRLDistributionPoints,
		Value: rawTLV(t, asn1.ClassUniversal, asn1.TagSequence, true, rawTLV(t, asn1.ClassUniversal, asn1.TagSequence, true, point))})
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.inter, &key.PublicKey, p.interKey)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	require.Equal(t, []string{"https://test.example/crl"}, leaf.CRLDistributionPoints)
	return leaf
}

// idpCRL is a CRL the root signs with an issuing distribution point.
func idpCRL(t *testing.T, p pki, idp []byte, entries ...x509.RevocationListEntry) *x509.RevocationList {
	der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{Number: big.NewInt(1),
		ThisUpdate: time.Now().Add(-time.Minute), NextUpdate: time.Now().Add(time.Hour), RevokedCertificateEntries: entries,
		ExtraExtensions: []pkix.Extension{{Id: asn1.ObjectIdentifier{2, 5, 29, 28}, Critical: true, Value: idp}}}, p.root, p.rootKey)
	require.NoError(t, err)
	list, err := x509.ParseRevocationList(der)
	require.NoError(t, err)
	return list
}

// indirectCRL is a CRL the root signs, marked indirect (RFC 5280 §5.2.5).
func indirectCRL(t *testing.T, p pki, entries ...x509.RevocationListEntry) *x509.RevocationList {
	idp, err := asn1.Marshal(struct {
		Indirect bool `asn1:"optional,tag:4"`
	}{true})
	require.NoError(t, err)
	return idpCRL(t, p, idp, entries...)
}

// TestCRLCheck: ATIS-1000074 §5.3.1 revocation, by a CRL in scope (RFC
// 5280 §§4.2.1.13, 5.2.5) that a trusted cert signed and that is current.
func TestCRLCheck(t *testing.T) {
	p := newPKI(t)
	indirect := indirectLeaf(t, p)
	someReasons := dpLeaf(t, p, rawTLV(t, asn1.ClassContextSpecific, 1, false, []byte{0x06, 0x40})) // keyCompromise only
	soon := time.Now().Add(time.Hour)
	revoked := func(serial int64) x509.RevocationListEntry {
		return x509.RevocationListEntry{SerialNumber: big.NewInt(serial), RevocationTime: time.Now()}
	}
	strangerKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	stranger := &x509.Certificate{SerialNumber: big.NewInt(9), Subject: p.inter.Subject, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: soon, KeyUsage: x509.KeyUsageCRLSign, BasicConstraintsValid: true, IsCA: true}
	strangerDER, _ := x509.CreateCertificate(rand.Reader, stranger, stranger, &strangerKey.PublicKey, strangerKey)
	stranger, _ = x509.ParseCertificate(strangerDER)
	issuedBy := func(serial int64, issuer *x509.Certificate) x509.RevocationListEntry {
		e := revoked(serial)
		e.ExtraExtensions = []pkix.Extension{{Id: asn1.ObjectIdentifier{2, 5, 29, 29}, Critical: true,
			Value: rawTLV(t, asn1.ClassUniversal, asn1.TagSequence, true, rawTLV(t, asn1.ClassContextSpecific, 4, true, issuer.RawSubject))}}
		return e
	}

	for _, tc := range []struct {
		name string
		leaf *x509.Certificate
		crl  *x509.RevocationList
		err  string
	}{
		{name: "nothing revoked", leaf: p.leaf, crl: crl(t, p.inter, p.interKey, soon)},
		{name: "leaf revoked", leaf: p.leaf, crl: crl(t, p.inter, p.interKey, soon, revoked(3)), err: "is revoked"},
		{name: "a delta CRL", leaf: p.leaf, crl: func() *x509.RevocationList {
			base, _ := asn1.Marshal(1)
			der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{Number: big.NewInt(2),
				ThisUpdate: time.Now().Add(-time.Minute), NextUpdate: soon,
				ExtraExtensions: []pkix.Extension{{Id: asn1.ObjectIdentifier{2, 5, 29, 27}, Critical: true, Value: base}}}, p.inter, p.interKey)
			require.NoError(t, err)
			list, _ := x509.ParseRevocationList(der)
			return list
		}(), err: "is a delta CRL"},
		{name: "the cert's distribution point covers some reasons only", leaf: someReasons, crl: crl(t, p.inter, p.interKey, soon), err: "covers only some revocation reasons"},
		{name: "a CRL from another issuer is out of scope", leaf: p.leaf, crl: crl(t, p.root, p.rootKey, soon), err: "not the cert's issuer"},
		{name: "indirect CRL, nothing revoked", leaf: indirect, crl: indirectCRL(t, p)},
		{name: "indirect CRL naming the leaf's issuer", leaf: indirect, crl: indirectCRL(t, p, issuedBy(4, p.inter)), err: "is revoked"},
		{name: "indirect CRL, issuer inherited from the entry before", leaf: indirect, crl: indirectCRL(t, p, issuedBy(77, p.inter), revoked(4)), err: "is revoked"},
		{name: "indirect CRL, the leaf's serial under the CRL's own issuer", leaf: indirect, crl: indirectCRL(t, p, revoked(4))},
		{name: "indirect CRL of CA certs only", leaf: indirect, crl: idpCRL(t, p, func() []byte {
			b, _ := asn1.Marshal(struct {
				CA       bool `asn1:"optional,tag:2"`
				Indirect bool `asn1:"optional,tag:4"`
			}{true, true})
			return b
		}()), err: "leaves this kind of cert out"},
		{name: "indirect CRL of some reasons only", leaf: indirect, crl: idpCRL(t, p, func() []byte {
			b, _ := asn1.Marshal(struct {
				Reasons  asn1.BitString `asn1:"optional,tag:3"`
				Indirect bool           `asn1:"optional,tag:4"`
			}{asn1.BitString{Bytes: []byte{0x40}, BitLength: 2}, true})
			return b
		}()), err: "only some revocation reasons"},
		{name: "indirect CRL for another distribution point", leaf: indirect, crl: idpCRL(t, p, func() []byte {
			uri := rawTLV(t, asn1.ClassContextSpecific, 6, false, []byte("https://test.example/other.crl"))
			name := rawTLV(t, asn1.ClassContextSpecific, 0, true, rawTLV(t, asn1.ClassContextSpecific, 0, true, uri))
			indirect := rawTLV(t, asn1.ClassContextSpecific, 4, false, []byte{0xff})
			return rawTLV(t, asn1.ClassUniversal, asn1.TagSequence, true, slices.Concat(name, indirect))
		}()), err: "is not the cert's"},
		{name: "cRLIssuer named, CRL not marked indirect", leaf: indirect, crl: crl(t, p.root, p.rootKey, soon), err: "not marked indirect"},
		{name: "cRLIssuer named, CRL from another issuer", leaf: indirect, crl: crl(t, p.inter, p.interKey, soon), err: "not the distribution point's cRLIssuer"},
		{name: "not yet valid", leaf: p.leaf, crl: func() *x509.RevocationList {
			der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{Number: big.NewInt(1),
				ThisUpdate: time.Now().Add(time.Hour), NextUpdate: time.Now().Add(2 * time.Hour)}, p.inter, p.interKey)
			require.NoError(t, err)
			list, _ := x509.ParseRevocationList(der)
			return list
		}(), err: "not valid until"},
		{name: "signed by an untrusted key", leaf: p.leaf, crl: crl(t, stranger, strangerKey, soon, revoked(3)), err: "not signed by a trusted issuer"},
		{name: "no nextUpdate", leaf: p.leaf, crl: func() *x509.RevocationList {
			c := crl(t, p.inter, p.interKey, soon)
			c.NextUpdate = time.Time{}
			return c
		}(), err: "no nextUpdate"},
		{name: "stale", leaf: p.leaf, crl: crl(t, p.inter, p.interKey, time.Now().Add(-time.Second)), err: "stale"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := CRLCheck{Anchors: []*x509.Certificate{p.root}, Fetch: func(url string) (*x509.RevocationList, error) {
				assert.Equal(t, "https://test.example/crl", url)
				return tc.crl, nil
			}}
			err := check.Check(tc.leaf, []*x509.Certificate{tc.leaf, p.inter, p.root})
			if tc.err == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.err)
		})
	}
	err := CRLCheck{Fetch: func(string) (*x509.RevocationList, error) { return nil, errors.New("unreachable") }}.
		Check(p.leaf, []*x509.Certificate{p.leaf, p.inter, p.root})
	require.ErrorContains(t, err, "unreachable", "a CRL that cannot be fetched fails verification")
}

// TestCRLCheckEachCert: an intermediate is checked against its own CRL,
// which its issuer signs, though the leaf's CRL is clean.
func TestCRLCheckEachCert(t *testing.T) {
	p := newPKI(t)
	interTmpl := *p.inter
	interTmpl.CRLDistributionPoints = []string{"https://test.example/root.crl"}
	der, err := x509.CreateCertificate(rand.Reader, &interTmpl, p.root, p.inter.PublicKey, p.rootKey)
	require.NoError(t, err)
	inter, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	soon := time.Now().Add(time.Hour)
	crls := map[string]*x509.RevocationList{
		"https://test.example/crl":      crl(t, inter, p.interKey, soon),
		"https://test.example/root.crl": crl(t, p.root, p.rootKey, soon, x509.RevocationListEntry{SerialNumber: inter.SerialNumber, RevocationTime: time.Now()}),
	}
	check := CRLCheck{Fetch: func(url string) (*x509.RevocationList, error) { return crls[url], nil }}
	err = check.Check(p.leaf, []*x509.Certificate{p.leaf, inter, p.root})
	require.ErrorContains(t, err, `"STI-CA"`)
}

// TestVerifierRevocationPath: Revocation gets the path crypto/x509
// verified, not extra certs the x5u bundle served.
func TestVerifierRevocationPath(t *testing.T) {
	root, leaf, leafKey := makeTestSTICA(t)
	trust := x509.NewCertPool()
	trust.AddCert(root)
	extra := newPKI(t).inter
	tok, err := Sign(PASSporT{Orig: OrigIdentity{TN: "15551234567"}, Dest: DestIdentity{TN: []string{"18005551234"}}, Attest: "A"},
		leafKey, "https://test.example/cert.pem")
	require.NoError(t, err)
	var got []*x509.Certificate
	_, err = Verifier{Roots: trust, Fetch: testFetch(leaf, extra), Revocation: func(_ *x509.Certificate, path []*x509.Certificate) error {
		got = path
		return nil
	}}.Verify(tok)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, leaf.Raw, got[0].Raw)
	assert.Equal(t, root.Raw, got[1].Raw, "the anchor, not the unrelated cert served beside the leaf")
}

// TestFetchCRL: a CRL served in DER or PEM under the x5u rules, cached
// until its nextUpdate.
func TestFetchCRL(t *testing.T) {
	p := newPKI(t)
	list := crl(t, p.inter, p.interKey, time.Now().Add(time.Hour))
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"DER", list.Raw},
		{"PEM", pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: list.Raw})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				_, _ = w.Write(tc.body)
			}))
			defer srv.Close()
			f := testFetcher(t, srv)
			now := time.Now()
			f.now = func() time.Time { return now }
			got, err := f.crl(srv.URL + "/crl")
			require.NoError(t, err)
			assert.Equal(t, list.Raw, got.Raw)
			_, err = f.crl(srv.URL + "/crl")
			require.NoError(t, err)
			assert.Equal(t, int32(1), hits.Load(), "cached")
			now = now.Add(2 * time.Hour)
			_, err = f.crl(srv.URL + "/crl")
			require.NoError(t, err)
			assert.Equal(t, int32(2), hits.Load(), "refetched past nextUpdate")
		})
	}
}

// TestVerifierRevocation: a SHAKEN PASSporT from a revoked leaf does not
// verify.
func TestVerifierRevocation(t *testing.T) {
	root, leaf, leafKey := makeTestSTICA(t)
	trust := x509.NewCertPool()
	trust.AddCert(root)
	tok, err := Sign(PASSporT{Orig: OrigIdentity{TN: "15551234567"}, Dest: DestIdentity{TN: []string{"18005551234"}}, Attest: "A"},
		leafKey, "https://test.example/cert.pem")
	require.NoError(t, err)
	vr := Verifier{Roots: trust, Fetch: testFetch(leaf), Revocation: func(l *x509.Certificate, _ []*x509.Certificate) error {
		assert.Equal(t, leaf.Raw, l.Raw)
		return errors.New("revoked")
	}}
	_, err = vr.Verify(tok)
	require.ErrorContains(t, err, "revoked")
}
