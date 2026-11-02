package stirshaken

import (
	"bytes"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	ctx509 "github.com/google/certificate-transparency-go/x509"
)

// SHAKENPolicyArc is the arc of the STI-PA's SHAKEN Certificate Policy;
// each CP version has its own OID under it (2.16.840.1.114569.1.1.4 for
// CP 1.4).
const SHAKENPolicyArc = "2.16.840.1.114569.1.1"

// oidKeyUsage is the Key Usage extension (RFC 5280 §4.2.1.3).
var oidKeyUsage = []int{2, 5, 29, 15}

// checkProfile checks a SHAKEN leaf against the ATIS-1000080 §6.4.1
// profile beyond its TNAuthList: Key Usage with digitalSignature, a CRL
// distribution point, one SHAKEN policy, and "SHAKEN <SPC>" in the CN.
func checkProfile(leaf *x509.Certificate, spc string) error {
	if leaf.KeyUsage != x509.KeyUsageDigitalSignature || !slices.ContainsFunc(leaf.Extensions, func(e pkix.Extension) bool {
		return e.Id.Equal(oidKeyUsage) && e.Critical
	}) {
		return errors.New("SHAKEN cert: Key Usage is not a critical digitalSignature alone (ATIS-1000080 §6.4.1)")
	}
	if len(leaf.CRLDistributionPoints) == 0 {
		return errors.New("SHAKEN cert: no CRL Distribution Points (ATIS-1000080 §6.4.1)")
	}
	if len(leaf.Policies) != 1 || !strings.HasPrefix(leaf.Policies[0].String(), SHAKENPolicyArc+".") {
		return fmt.Errorf("SHAKEN cert: Certificate Policies %v, want one SHAKEN policy under %s (ATIS-1000080 §6.4.1)", leaf.Policies, SHAKENPolicyArc)
	}
	if !namesSPC(leaf.Subject.CommonName, spc) {
		return fmt.Errorf("SHAKEN cert: CN %q does not name %q (ATIS-1000080 §6.4.1)", leaf.Subject.CommonName, "SHAKEN "+spc)
	}
	return nil
}

// CRLFetcher returns the CRL a distribution point URL serves.
type CRLFetcher func(url string) (*x509.RevocationList, error)

// FetchCRL is the default CRLFetcher: the CRL at an https URL, under the
// x5u rules (fetch.go), DER or PEM, cached until its nextUpdate.
func FetchCRL(rawURL string) (*x509.RevocationList, error) { return defaultFetcher.crl(rawURL) }

func (f *httpsFetcher) crl(rawURL string) (*x509.RevocationList, error) {
	f.mu.Lock()
	cached, ok := f.crls[rawURL]
	f.mu.Unlock()
	if ok && f.now().Before(cached.NextUpdate) {
		return cached, nil
	}
	v, err, _ := f.group.Do("crl "+rawURL, func() (any, error) {
		// A fetch that finished while this caller waited left its CRL.
		f.mu.Lock()
		cached, ok := f.crls[rawURL]
		f.mu.Unlock()
		if ok && f.now().Before(cached.NextUpdate) {
			return cached, nil
		}
		body, _, err := f.get(rawURL)
		if err != nil {
			return nil, err
		}
		if block, _ := pem.Decode(body); block != nil && block.Type == "X509 CRL" {
			body = block.Bytes
		}
		crl, err := x509.ParseRevocationList(body)
		if err != nil {
			return nil, fmt.Errorf("CRL %s: %w", rawURL, err)
		}
		f.mu.Lock()
		f.crls[rawURL] = crl
		f.mu.Unlock()
		return crl, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*x509.RevocationList), nil
}

// CRLCheck fails a verified path a CRL revokes (ATIS-1000074 §5.3.1).
// Each certificate below the anchor with a CRL distribution point has its
// CRL fetched, the leaf's required; each CRL must be signed by a cert of
// the path or of anchors and be current, and none may list a certificate
// of the path below the anchor.
type CRLCheck struct {
	Anchors []*x509.Certificate
	Fetch   CRLFetcher // nil is FetchCRL
	now     func() time.Time
}

// Check is a Verifier's Revocation; path is the verified chain, leaf
// first, anchor last.
func (c CRLCheck) Check(leaf *x509.Certificate, path []*x509.Certificate) error {
	if len(leaf.CRLDistributionPoints) == 0 {
		return errors.New("revocation: cert has no CRL Distribution Points")
	}
	fetch, now := c.Fetch, c.now
	if fetch == nil {
		fetch = FetchCRL
	}
	if now == nil {
		now = time.Now
	}
	below := path[:max(len(path)-1, 1)] // the anchor revokes nothing of its own
	signers := slices.Concat(path, c.Anchors)
	for _, cert := range below {
		if len(cert.CRLDistributionPoints) == 0 {
			continue
		}
		url := cert.CRLDistributionPoints[0]
		crl, err := fetch(url)
		if err != nil {
			return fmt.Errorf("revocation: %w", err)
		}
		parsed, err := validCRL(crl, cert, signers, now())
		if err != nil {
			if c.Fetch == nil {
				defaultFetcher.forgetCRL(url) // a server fixing it is heard at once
			}
			return fmt.Errorf("revocation: CRL %s: %w", url, err)
		}
		for _, revoked := range below {
			if listed(parsed, revoked) {
				return fmt.Errorf("revocation: %q (serial %s) is revoked (CRL %s)", revoked.Subject.CommonName, revoked.SerialNumber, url)
			}
		}
	}
	return nil
}

// validCRL checks the CRL cert's distribution point named: signed by one
// of signers, current at t with a nextUpdate (ATIS-1000080), and in scope
// (RFC 5280 §§4.2.1.13, 5.2.5): issued by the point's cRLIssuer and
// marked indirect when the point names one, else by cert's issuer.
func validCRL(crl *x509.RevocationList, cert *x509.Certificate, signers []*x509.Certificate, t time.Time) (*ctx509.CertificateList, error) {
	if !slices.ContainsFunc(signers, func(issuer *x509.Certificate) bool {
		return bytes.Equal(issuer.RawSubject, crl.RawIssuer) && crl.CheckSignatureFrom(issuer) == nil
	}) {
		return nil, errors.New("not signed by a trusted issuer")
	}
	switch {
	case crl.NextUpdate.IsZero():
		return nil, errors.New("has no nextUpdate")
	case t.Before(crl.ThisUpdate):
		return nil, fmt.Errorf("not valid until %s", crl.ThisUpdate.Format(time.RFC3339))
	case t.After(crl.NextUpdate):
		return nil, fmt.Errorf("stale since %s", crl.NextUpdate.Format(time.RFC3339))
	}
	parsed, err := ctx509.ParseCertificateListDER(crl.Raw)
	if parsed == nil {
		return nil, err // fatal; a non-fatal error comes with the list
	}
	crlIssuer, err := distributionPointIssuer(cert)
	if err != nil {
		return nil, err
	}
	switch {
	case crlIssuer == "" && crl.Issuer.String() != cert.Issuer.String():
		return nil, fmt.Errorf("issued by %q, not the cert's issuer %q", crl.Issuer, cert.Issuer)
	case crlIssuer != "" && crl.Issuer.String() != crlIssuer:
		return nil, fmt.Errorf("issued by %q, not the distribution point's cRLIssuer %q", crl.Issuer, crlIssuer)
	case crlIssuer != "" && !parsed.TBSCertList.IssuingDistributionPoint.IndirectCRL:
		return nil, errors.New("the distribution point names a cRLIssuer, and the CRL is not marked indirect")
	}
	// A partitioned CRL is no proof the cert is clean (RFC 5280 §5.2.5).
	idp, dpNames := parsed.TBSCertList.IssuingDistributionPoint, parsed.TBSCertList.IssuingDPFullNames.URIs
	switch {
	case idp.OnlyContainsUserCerts && cert.IsCA, idp.OnlyContainsCACerts && !cert.IsCA, idp.OnlyContainsAttributeCerts:
		return nil, errors.New("its issuing distribution point leaves this kind of cert out")
	case idp.OnlySomeReasons.BitLength > 0:
		return nil, errors.New("it covers only some revocation reasons")
	case len(dpNames) > 0 && !slices.Contains(dpNames, cert.CRLDistributionPoints[0]):
		return nil, fmt.Errorf("its issuing distribution point %v is not the cert's %s", dpNames, cert.CRLDistributionPoints[0])
	}
	return parsed, nil
}

// distributionPoint is RFC 5280 §4.2.1.13's; crypto/x509 decodes it but
// keeps only the URIs.
type distributionPoint struct {
	DistributionPoint asn1.RawValue  `asn1:"optional,tag:0"`
	Reasons           asn1.BitString `asn1:"optional,tag:1"`
	CRLIssuer         asn1.RawValue  `asn1:"optional,tag:2"`
}

// distributionPointIssuer is the directoryName of the cRLIssuer of cert's
// first CRL distribution point, "" when it names none.
func distributionPointIssuer(cert *x509.Certificate) (string, error) {
	for _, ext := range cert.Extensions {
		if !ext.Id.Equal(oidCRLDistributionPoints) {
			continue
		}
		var points []distributionPoint
		if _, err := asn1.Unmarshal(ext.Value, &points); err != nil {
			return "", fmt.Errorf("CRL distribution points: malformed: %w", err)
		} else if len(points) == 0 {
			return "", errors.New("CRL distribution points: empty")
		}
		// GeneralNames, tagged implicitly: the names follow one another.
		for rest := points[0].CRLIssuer.Bytes; len(rest) > 0; {
			var name asn1.RawValue
			var err error
			if rest, err = asn1.Unmarshal(rest, &name); err != nil {
				return "", fmt.Errorf("cRLIssuer: malformed: %w", err)
			}
			if name.Class == asn1.ClassContextSpecific && name.Tag == 4 { // directoryName
				var rdn pkix.RDNSequence
				if _, err := asn1.Unmarshal(name.Bytes, &rdn); err != nil {
					return "", fmt.Errorf("cRLIssuer: malformed: %w", err)
				}
				var n pkix.Name
				n.FillFromRDNSequence(&rdn)
				return n.String(), nil
			}
		}
	}
	return "", nil
}

var oidCRLDistributionPoints = asn1.ObjectIdentifier{2, 5, 29, 31}

func (f *httpsFetcher) forgetCRL(rawURL string) {
	f.mu.Lock()
	delete(f.crls, rawURL)
	f.mu.Unlock()
}

// listed reports whether crl revokes cert: an entry with its serial whose
// issuer is cert's. An entry's issuer is the CRL's until a certificateIssuer
// names another, which later entries inherit (RFC 5280 §5.3.3).
func listed(crl *ctx509.CertificateList, cert *x509.Certificate) bool {
	issuer := crl.TBSCertList.Issuer.String()
	for _, e := range crl.TBSCertList.RevokedCertificates {
		if names := e.Issuer.DirectoryNames; len(names) > 0 {
			issuer = names[0].String()
		}
		if e.SerialNumber.Cmp(cert.SerialNumber) == 0 && issuer == cert.Issuer.String() {
			return true
		}
	}
	return false
}

// namesSPC reports whether cn holds the words "SHAKEN" and spc in a row.
func namesSPC(cn, spc string) bool {
	words := strings.Fields(cn)
	for i := 1; i < len(words); i++ {
		if words[i-1] == "SHAKEN" && words[i] == spc {
			return true
		}
	}
	return false
}
