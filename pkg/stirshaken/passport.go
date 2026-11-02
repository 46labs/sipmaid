// Package stirshaken implements RFC 8224 (Identity header), RFC 8225
// (PASSporT JWT), and RFC 8226 cert handling sufficient for sipmaid tests
// to sign and verify caller-identity assertions on SIP INVITE messages.
// SHAKEN-specific claims (attest A/B/C, origid) from ATIS-1000074 are
// included as optional fields on PASSporT.
//
// Scope: MVP for sipmaid test scenarios. Caller supplies cert + key
// material and trust anchors via Participant config; this package does
// not generate or manage a CA. Cert URL fetching (info= parameter) is
// supported via http.Get but tests typically use file:// URLs or
// out-of-band cert delivery.
package stirshaken

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/asn1"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// STIRShakenEKU is the id-kp-stirShaken Extended Key Usage from
// RFC 8226 §10.1.7. STIR/SHAKEN-issued leaf certs MUST carry this EKU;
// verifiers MUST reject leaves that lack it (RFC 8226 §10.1, last
// paragraph). Go's stdlib does not ship this constant, so the OID is
// declared here and matched against Certificate.UnknownExtKeyUsage.
// Exported so tests and CA tooling can stamp it onto leaf certs.
var STIRShakenEKU = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 3, 30}

// hasSTIRShakenEKU returns true if cert carries the id-kp-stirShaken
// EKU. Standard EKU values are surfaced by Go in ExtKeyUsage; unknown
// values (including id-kp-stirShaken) land in UnknownExtKeyUsage.
func hasSTIRShakenEKU(cert *x509.Certificate) bool {
	for _, oid := range cert.UnknownExtKeyUsage {
		if oid.Equal(STIRShakenEKU) {
			return true
		}
	}
	return false
}

// PASSporT is the RFC 8225 token payload, plus the SHAKEN extension
// claims defined in ATIS-1000074. Field tags use compact JSON keys per
// the RFC (orig/dest, not Orig/Dest). The fields are declared in key
// order: RFC 8225 §9 serializes the claims with lexicographically sorted
// keys, and a verifier that rebuilds the signed form expects it.
//
// Note: RFC 8225 §5.2.1 vs §5.2.2 require asymmetric shapes for the
// orig and dest claims — orig.tn is a single string, dest.tn is an
// array. PASSporTs that violate that asymmetry are non-conformant and
// will be rejected by standards-conformant verifiers (and ours).
type PASSporT struct {
	// Attest — SHAKEN attestation level (ATIS-1000074 §5.2.3): "A"
	// (full), "B" (partial), "C" (gateway). Empty in plain RFC 8224 mode.
	Attest string `json:"attest,omitempty"`
	// Dest — destination identities (array of TNs OR array of URIs).
	// RFC 8225 §5.2.2 — a single SIP message can fan out to multiple
	// destinations (conferences, broadcast), so this claim is plural
	// even when only one dest exists.
	Dest DestIdentity `json:"dest"`
	// Iat — Issued At, seconds since Unix epoch. RFC 8225 §5.1.1.
	Iat int64 `json:"iat"`
	// Orig — originating identity (one TN OR one URI). RFC 8225 §5.2.1.
	Orig OrigIdentity `json:"orig"`
	// Origid — a UUID for the call's origination (ATIS-1000074 §5.2.3,
	// RFC 8588 §5), required beside attest.
	Origid string `json:"origid,omitempty"`
}

// CanonicalTN is tn in RFC 8224 §8.3 canonical form: the leading "+" and
// visual separators removed, digits, "#" and "*" kept. A "+" elsewhere
// stays, so a malformed number stays malformed.
func CanonicalTN(tn string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '-', '.', '(', ')', ' ':
			return -1
		}
		return r
	}, strings.TrimPrefix(tn, "+"))
}

// OrigIdentity is the originating-party claim shape per RFC 8225 §5.2.1.
// Exactly one of TN or URI must be set; both are single-valued.
type OrigIdentity struct {
	TN  string `json:"tn,omitempty"`
	URI string `json:"uri,omitempty"`
}

// DestIdentity is the destination-party claim shape per RFC 8225 §5.2.2.
// Either TN (array of E.164) or URI (array of SIP URIs) must be set;
// both are arrays even when only one destination is present.
type DestIdentity struct {
	TN  []string `json:"tn,omitempty"`
	URI []string `json:"uri,omitempty"`
}

// Valid is a no-op claim validator. jwt.Claims requires this method but
// PASSporT does not define exp/nbf claims; iat is the only time field.
// Call ValidateFreshness explicitly if you want a max-age check.
func (p PASSporT) GetExpirationTime() (*jwt.NumericDate, error) { return nil, nil }
func (p PASSporT) GetNotBefore() (*jwt.NumericDate, error)      { return nil, nil }
func (p PASSporT) GetIssuedAt() (*jwt.NumericDate, error) {
	if p.Iat == 0 {
		return nil, nil
	}
	return jwt.NewNumericDate(time.Unix(p.Iat, 0)), nil
}
func (p PASSporT) GetIssuer() (string, error)  { return "", nil }
func (p PASSporT) GetSubject() (string, error) { return "", nil }
func (p PASSporT) GetAudience() (jwt.ClaimStrings, error) {
	return nil, nil
}

// Sign produces a PASSporT in compact JWT form using ES256 (ECDSA P-256
// + SHA-256, the only signing algorithm RFC 8224 §5.3.1 allows). x5u is
// the cert URL embedded in the protected header per RFC 8224 §5.2;
// verifiers fetch the cert from this URL to validate the signature.
// The ppt extension header is set to "shaken" when Attest is non-empty
// (the SHAKEN profile), otherwise omitted (plain RFC 8224 mode). TNs are
// signed in canonical form, and a SHAKEN PASSporT with no origid gets a
// random one.
func Sign(claims PASSporT, key *ecdsa.PrivateKey, x5u string) (string, error) {
	if key == nil {
		return "", errors.New("stirshaken: nil signing key")
	}
	if x5u == "" {
		return "", errors.New("stirshaken: empty cert URL (x5u)")
	}
	if claims.Iat == 0 {
		claims.Iat = time.Now().Unix()
	}
	claims.Orig.TN = CanonicalTN(claims.Orig.TN)
	dest := make([]string, len(claims.Dest.TN))
	for i, tn := range claims.Dest.TN {
		dest[i] = CanonicalTN(tn)
	}
	claims.Dest.TN = dest
	if claims.Attest != "" && claims.Origid == "" {
		claims.Origid = uuid.NewString()
	}

	tok := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	tok.Header["x5u"] = x5u
	tok.Header["typ"] = "passport"
	if claims.Attest != "" {
		tok.Header["ppt"] = "shaken"
	}
	return tok.SignedString(key)
}

// JWTHeader exposes the protected-header fields of a compact PASSporT
// JWT that callers need to cross-check against the surrounding RFC 8224
// Identity header parameters.
type JWTHeader struct {
	Alg string // signature algorithm — must equal SIP header's alg=
	X5U string // cert URL — must equal SIP header's info= URL
	Ppt string // PASSporT extension — should equal SIP header's ppt=
	Typ string // token type — RFC 8225 §6 mandates "passport"
}

// ParseJWTHeader decodes the protected-header segment of a compact JWT
// without verifying the signature. Returns the fields RFC 8224 §5
// expects sipmaid to cross-check against the Identity SIP-header
// parameters before trusting the token.
func ParseJWTHeader(token string) (JWTHeader, error) {
	var h JWTHeader
	parsed, _, err := jwt.NewParser().ParseUnverified(token, jwt.MapClaims{})
	if err != nil {
		return h, fmt.Errorf("parse JWT header: %w", err)
	}
	if v, ok := parsed.Header["alg"].(string); ok {
		h.Alg = v
	}
	if v, ok := parsed.Header["x5u"].(string); ok {
		h.X5U = v
	}
	if v, ok := parsed.Header["ppt"].(string); ok {
		h.Ppt = v
	}
	if v, ok := parsed.Header["typ"].(string); ok {
		h.Typ = v
	}
	return h, nil
}

// Verify parses a compact JWT, fetches/validates the cert at x5u against
// the supplied trust roots, and verifies the ES256 signature. Returns
// the parsed PASSporT on success.
//
// fetchCert is injected so tests can substitute a hermetic fetcher
// (file://, in-memory map) without an HTTPS server. Production callers
// pass HTTPFetchCert (defined in cert.go) which performs a real GET.
func Verify(token string, trustRoots *x509.CertPool, fetchCert func(url string) (*x509.Certificate, error)) (*PASSporT, error) {
	if fetchCert == nil {
		return nil, errors.New("stirshaken: nil cert fetcher")
	}
	if trustRoots == nil {
		return nil, errors.New("stirshaken: nil trust roots")
	}

	var passport PASSporT
	parsed, err := jwt.ParseWithClaims(token, &passport, func(t *jwt.Token) (any, error) {
		if t.Method.Alg() != "ES256" {
			return nil, fmt.Errorf("unsupported alg %q (RFC 8224 mandates ES256)", t.Method.Alg())
		}
		x5u, _ := t.Header["x5u"].(string)
		if x5u == "" {
			return nil, errors.New("missing x5u header (RFC 8224 §5.2)")
		}
		cert, err := fetchCert(x5u)
		if err != nil {
			return nil, fmt.Errorf("fetch cert from %s: %w", x5u, err)
		}
		// Validate cert against trust roots before trusting its public
		// key. KeyUsages=ExtKeyUsageAny so the stdlib does not reject
		// the leaf for missing serverAuth/clientAuth — STI leaf certs
		// carry id-kp-stirShaken (not serverAuth), which our explicit
		// EKU check below enforces.
		if _, err := cert.Verify(x509.VerifyOptions{
			Roots:     trustRoots,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
		}); err != nil {
			return nil, fmt.Errorf("cert chain validation: %w", err)
		}
		// RFC 8226 §10.1 mandates the id-kp-stirShaken EKU on leaf
		// certs that sign PASSporTs. A cert that chains to a trusted
		// STI root but lacks this EKU is being used outside its
		// authorized purpose — reject before trusting its public key.
		if !hasSTIRShakenEKU(cert) {
			return nil, errors.New("cert lacks id-kp-stirShaken EKU (RFC 8226 §10.1)")
		}
		pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
		if !ok {
			return nil, fmt.Errorf("cert public key is %T, want *ecdsa.PublicKey", cert.PublicKey)
		}
		return pub, nil
	}, jwt.WithValidMethods([]string{"ES256"}))

	if err != nil {
		return nil, err
	}
	if !parsed.Valid {
		return nil, errors.New("invalid token")
	}
	if parsed.Header["ppt"] == "shaken" {
		if err := checkSHAKEN(passport); err != nil {
			return nil, err
		}
	}
	return &passport, nil
}

// checkSHAKEN enforces the SHAKEN claims (ATIS-1000074 §5.2.3): attest
// A, B or C, and an origid.
func checkSHAKEN(p PASSporT) error {
	switch p.Attest {
	case "A", "B", "C":
	default:
		return fmt.Errorf("SHAKEN PASSporT attest=%q is not A, B or C (ATIS-1000074 §5.2.3)", p.Attest)
	}
	if p.Origid == "" {
		return errors.New("SHAKEN PASSporT has no origid (ATIS-1000074 §5.2.3)")
	}
	if _, err := uuid.Parse(p.Origid); err != nil {
		return fmt.Errorf("SHAKEN PASSporT origid=%q is not a UUID (RFC 8588 §5)", p.Origid)
	}
	return nil
}

// ValidateFreshness returns an error if the iat claim is older than maxAge.
// RFC 8224 does not mandate a fresh-iat window, but verifiers commonly
// reject PASSporTs older than ~60 seconds to limit replay attack surface.
func ValidateFreshness(passport *PASSporT, maxAge time.Duration) error {
	if passport.Iat == 0 {
		return errors.New("missing iat claim")
	}
	age := time.Since(time.Unix(passport.Iat, 0))
	if age > maxAge {
		return fmt.Errorf("PASSporT iat is %v old (max %v)", age, maxAge)
	}
	if age < -5*time.Second {
		// Future-dated tokens — small clock-skew window allowed.
		return fmt.Errorf("PASSporT iat is %v in the future", -age)
	}
	return nil
}

// MarshalCompact returns the canonical wire form of the PASSporT.
// Useful for tests that need to inspect the JSON shape.
func (p PASSporT) MarshalCompact() ([]byte, error) {
	return json.Marshal(p)
}
