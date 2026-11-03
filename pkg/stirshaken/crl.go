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
	"time"

	ctx509 "github.com/google/certificate-transparency-go/x509"
)

// CRLFetcher returns the CRL a distribution point URL serves.
type CRLFetcher func(url string) (*x509.RevocationList, error)

// FetchCRL is the default CRLFetcher: the CRL at an https URL, under the
// x5u rules (fetch.go), DER or PEM, cached until its nextUpdate.
func FetchCRL(rawURL string) (*x509.RevocationList, error) { return defaultFetcher.crl(rawURL) }

func (f *httpsFetcher) crl(rawURL string) (*x509.RevocationList, error) {
	v, err := f.load("crl "+rawURL, func() (any, time.Time, error) {
		body, _, err := f.get(rawURL)
		if err != nil {
			return nil, time.Time{}, err
		}
		if block, _ := pem.Decode(body); block != nil && block.Type == "X509 CRL" {
			body = block.Bytes
		}
		crl, err := x509.ParseRevocationList(body)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("CRL %s: %w", rawURL, err)
		}
		return crl, crl.NextUpdate, nil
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
				defaultFetcher.forget("crl " + url) // a server fixing it is heard at once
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
	// A delta lists only changes since its base (RFC 5280 §5.2.4).
	if parsed.TBSCertList.BaseCRLNumber >= 0 {
		return nil, errors.New("is a delta CRL, no proof the cert is clean")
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
// first CRL distribution point, "" when it names none. A point limited to
// some reasons is refused: its CRL is no proof the cert is clean.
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
		if points[0].Reasons.BitLength > 0 {
			return "", errors.New("the cert's distribution point covers only some revocation reasons")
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
