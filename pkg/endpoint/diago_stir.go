package endpoint

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/46labs/sipmaid/pkg/stirshaken"
	"github.com/46labs/sipmaid/pkg/types"
)

// stirFreshness bounds how old a PASSporT iat claim may be before
// verifyIdentityHeader rejects it. RFC 8224 §5.4 leaves the value to
// implementation policy; 60s matches common STIR/SHAKEN deployments
// and ATIS-1000074 §6 "freshness" guidance. A future round may make
// this Participant-configurable; for now it is a package constant.
const stirFreshness = 60 * time.Second

// loadSTIRConfig populates the STIR/SHAKEN-related fields on Diago from
// the participant configuration. Each block (sign config, verify config)
// is independent — an endpoint can sign only, verify only, both, or
// neither. PEM files are read once at Start time; certs and keys are
// then in memory for the endpoint lifetime.
func (d *Diago) loadSTIRConfig(cfg types.Participant) error {
	// Sign side: cert + private key + cert URL all required together.
	signFieldsSet := cfg.STIRCertFile != "" || cfg.STIRKeyFile != "" || cfg.STIRCertURL != ""
	if signFieldsSet {
		if cfg.STIRCertFile == "" || cfg.STIRKeyFile == "" || cfg.STIRCertURL == "" {
			return errors.New("stir_cert, stir_key, and stir_cert_url must all be set together")
		}
		certPEM, err := os.ReadFile(cfg.STIRCertFile)
		if err != nil {
			return fmt.Errorf("read stir_cert %q: %w", cfg.STIRCertFile, err)
		}
		// The leaf, then any intermediates, served together at the cert URL.
		chain, err := stirshaken.ParseChain(certPEM)
		if err != nil {
			return fmt.Errorf("stir_cert %q: %w", cfg.STIRCertFile, err)
		}
		d.stirChain = chain

		keyPEM, err := os.ReadFile(cfg.STIRKeyFile)
		if err != nil {
			return fmt.Errorf("read stir_key %q: %w", cfg.STIRKeyFile, err)
		}
		keyBlock, _ := pem.Decode(keyPEM)
		if keyBlock == nil {
			return fmt.Errorf("stir_key %q: expected PEM block", cfg.STIRKeyFile)
		}
		// Accept both PKCS#8 and SEC 1 EC private key encodings.
		var ecKey *ecdsa.PrivateKey
		switch keyBlock.Type {
		case "EC PRIVATE KEY":
			ecKey, err = x509.ParseECPrivateKey(keyBlock.Bytes)
		case "PRIVATE KEY":
			generic, perr := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
			if perr != nil {
				err = perr
				break
			}
			var ok bool
			ecKey, ok = generic.(*ecdsa.PrivateKey)
			if !ok {
				return fmt.Errorf("stir_key %q: not an ECDSA key (got %T)", cfg.STIRKeyFile, generic)
			}
		default:
			return fmt.Errorf("stir_key %q: unexpected PEM type %q", cfg.STIRKeyFile, keyBlock.Type)
		}
		if err != nil {
			return fmt.Errorf("stir_key %q: parse: %w", cfg.STIRKeyFile, err)
		}
		d.stirSignKey = ecKey
		d.stirCertURL = cfg.STIRCertURL
		// Upper-cased here, after {var} resolution, not at parse.
		d.stirAttest = strings.ToUpper(cfg.STIRAttest)
		switch d.stirAttest {
		case "", "A", "B", "C":
		default:
			return fmt.Errorf("stir_attest %q: SHAKEN attestation is A, B or C (ATIS-1000074 §5.2.3)", cfg.STIRAttest)
		}
	}

	// Verify side: trust anchors file is the only required field.
	if cfg.STIRTrustAnchorsFile != "" {
		bundle, err := os.ReadFile(cfg.STIRTrustAnchorsFile)
		if err != nil {
			return fmt.Errorf("read stir_trust_anchors %q: %w", cfg.STIRTrustAnchorsFile, err)
		}
		anchors, err := stirshaken.ParseChain(bundle)
		if err != nil {
			return fmt.Errorf("stir_trust_anchors %q: %w", cfg.STIRTrustAnchorsFile, err)
		}
		pool := x509.NewCertPool()
		for _, c := range anchors {
			pool.AddCert(c)
		}
		d.stirTrustAnchors, d.stirAnchors = pool, anchors
	}
	return nil
}

// signIdentityHeader produces a complete RFC 8224 Identity header value
// for an outgoing INVITE. destTNs accepts the array shape RFC 8225
// §5.2.2 mandates; for a single callee, pass a one-element slice. Both
// orig and dest values must be valid E.164 numbers — sipmaid's STIR
// policy refuses to sign non-E.164 claims because verifiers (including
// our own bindPASSporTToRequest) would reject them.
func (d *Diago) signIdentityHeader(origTN string, destTNs []string) (string, error) {
	if d.stirSignKey == nil {
		return "", errors.New("STIR signing not configured")
	}
	if !isE164(origTN) {
		return "", fmt.Errorf("STIR sign: orig TN %q is not a valid E.164 number", origTN)
	}
	if len(destTNs) == 0 {
		return "", errors.New("STIR sign: no destination TNs supplied")
	}
	for _, d := range destTNs {
		if !isE164(d) {
			return "", fmt.Errorf("STIR sign: dest TN %q is not a valid E.164 number", d)
		}
	}
	claims := stirshaken.PASSporT{
		Orig:   stirshaken.OrigIdentity{TN: origTN},
		Dest:   stirshaken.DestIdentity{TN: destTNs},
		Attest: d.stirAttest,
	}
	token, err := stirshaken.Sign(claims, d.stirSignKey, d.stirCertURL)
	if err != nil {
		return "", err
	}
	hdr := stirshaken.IdentityHeader{Token: token, Info: d.stirCertURL, Alg: "ES256"}
	if d.stirAttest != "" {
		hdr.Ppt = "shaken"
	}
	return stirshaken.EncodeIdentityHeader(hdr)
}

// verifyIdentityHeader parses and verifies an Identity header from an
// incoming INVITE. Stores the result in d.currentCall.lastReceivedSTIR; non-fatal
// errors are returned as a STIRResult with Verified=false and Error set
// so tests can assert on either success or specific failure modes.
//
// The req argument is required for RFC 8224 §6.4.1 binding: after the
// signature + cert chain pass, the verifier MUST confirm the PASSporT's
// orig.tn / dest.tn claims match the SIP message's From / To identity.
// Otherwise an attacker could replay a valid Identity header onto a
// different call and still be marked verified.
func (d *Diago) verifyIdentityHeader(c *call, req *sip.Request, rawHeader string) {
	if d.stirTrustAnchors == nil {
		return // verification disabled
	}
	result := &types.STIRResult{}

	finalize := func() {
		c.mu.Lock()
		c.lastReceivedSTIR = result
		c.mu.Unlock()
	}

	parsed, err := stirshaken.DecodeIdentityHeader(rawHeader)
	if err != nil {
		result.Error = fmt.Errorf("decode: %w", err)
		finalize()
		return
	}
	// Cross-check the SIP-header parameters against the JWT protected
	// header. RFC 8224 §5 expects the verifier to honor both layers;
	// silently trusting the JWT header's x5u/alg over the SIP-level
	// info=/alg= lets a malicious sender publish one URL on the wire
	// while pointing the JWT at a different cert.
	jwtHdr, err := stirshaken.ParseJWTHeader(parsed.Token)
	if err != nil {
		result.Error = fmt.Errorf("decode JWT header: %w", err)
		finalize()
		return
	}
	if jwtHdr.X5U == "" {
		result.Error = errors.New("JWT header missing x5u")
		finalize()
		return
	}
	if jwtHdr.X5U != parsed.Info {
		result.Error = fmt.Errorf("identity info=%q does not match JWT x5u=%q", parsed.Info, jwtHdr.X5U)
		finalize()
		return
	}
	if parsed.Alg != "" && jwtHdr.Alg != "" && parsed.Alg != jwtHdr.Alg {
		result.Error = fmt.Errorf("identity alg=%q does not match JWT alg=%q", parsed.Alg, jwtHdr.Alg)
		finalize()
		return
	}
	// RFC 8224 §4.1 / ATIS-1000074: the SHAKEN PASSporT extension
	// requires both layers to advertise it consistently. If the JWT
	// claims ppt="shaken", the SIP Identity header MUST also carry
	// ppt=shaken; conversely an Identity header advertising a ppt
	// extension that the JWT does not honor is also a mismatch.
	if parsed.Ppt != jwtHdr.Ppt {
		result.Error = fmt.Errorf("identity ppt=%q does not match JWT ppt=%q", parsed.Ppt, jwtHdr.Ppt)
		finalize()
		return
	}
	if jwtHdr.Typ != "" && jwtHdr.Typ != "passport" {
		result.Error = fmt.Errorf("JWT typ=%q not %q (RFC 8225 §6)", jwtHdr.Typ, "passport")
		finalize()
		return
	}
	// Cert fetch: default to HTTPFetchCert for any x5u. When the local
	// endpoint also publishes a signing cert, we additionally serve
	// our own cert from memory for our own URL — that avoids needing
	// an HTTPS server in hermetic tests where signer and verifier are
	// co-resident, AND it does not poison the bidirectional case
	// (signer A and signer B exchanging INVITEs each verified by the
	// other): when the incoming x5u does not match our local URL, the
	// fetcher MUST fall through to HTTPFetchCert instead of failing.
	remote := d.stirFetch
	if remote == nil {
		remote = stirshaken.HTTPFetchCert
	}
	fetcher := remote
	if d.stirChain != nil {
		fetcher = func(url string) ([]*x509.Certificate, error) {
			if url == d.stirCertURL {
				return d.stirChain, nil
			}
			return remote(url)
		}
	}
	// A SHAKEN chain is checked against its CRL (ATIS-1000074 §5.3.1).
	verified, err := stirshaken.Verifier{
		Roots:      d.stirTrustAnchors,
		Fetch:      fetcher,
		Revocation: stirshaken.CRLCheck{Anchors: d.stirAnchors, Fetch: d.stirCRL}.Check,
	}.Verify(parsed.Token)
	if err != nil {
		result.Error = err
		finalize()
		return
	}

	// PASSporT-to-SIP binding (RFC 8224 §6.4.1). Stage these into the
	// result first so callers can see what the PASSporT claimed even
	// when downstream checks reject the call.
	passport := &verified.PASSporT
	result.SPC = verified.SPC
	result.Attest = passport.Attest
	result.Origid = passport.Origid
	result.OrigTN = passport.Orig.TN
	result.DestTNs = passport.Dest.TN

	// Freshness check (RFC 8224 §5.4 — verifiers SHOULD reject stale
	// PASSporTs to limit replay attack surface). Sixty seconds is the
	// commonly-cited industry default; ATIS-1000074 does not mandate a
	// specific value but expects "freshness."
	if err := stirshaken.ValidateFreshness(passport, stirFreshness); err != nil {
		result.Error = fmt.Errorf("freshness: %w", err)
		finalize()
		return
	}

	if err := bindPASSporTToRequest(passport, req); err != nil {
		result.Error = err
		finalize()
		return
	}

	result.Verified = true
	finalize()
}

// bindPASSporTToRequest enforces RFC 8224 §6.4.1 under sipmaid's strict
// E.164 policy: the PASSporT's orig.tn MUST be a valid E.164 number equal
// to the INVITE's From-user (also a valid E.164), and the PASSporT's
// dest.tn array MUST contain a valid E.164 entry equal to the INVITE's
// To-user, each compared in canonical form (RFC 8224 §8.3), so a claim
// with or without the "+" binds. Any non-E.164 value — on either the PASSporT
// or the SIP message — is rejected outright; this is intentionally
// stricter than RFC 8225 (which permits URI-only claims) because the
// policy is "TN-based STIR/SHAKEN, no soft passes." URI-only callers
// can be added in a future round.
func bindPASSporTToRequest(p *stirshaken.PASSporT, req *sip.Request) error {
	from := req.From()
	if from == nil {
		return errors.New("identity binding: INVITE has no From header")
	}
	to := req.To()
	if to == nil {
		return errors.New("identity binding: INVITE has no To header")
	}

	// Each P-Asserted-Identity TN, then From (ATIS-1000074 §5.3.1).
	asserted, fromTN := assertedTNs(req), stirTN(from.Address.User)
	if len(asserted) == 0 && !isE164(fromTN) {
		return fmt.Errorf("identity binding: From user %q is not a valid E.164 number", from.Address.User)
	}
	if !isE164Claim(p.Orig.TN) {
		return fmt.Errorf("identity binding: orig.tn=%q is not a valid E.164 number", p.Orig.TN)
	}
	candidates := slices.Concat(asserted, []string{fromTN})
	if !slices.ContainsFunc(candidates, func(tn string) bool {
		return isE164(tn) && stirshaken.CanonicalTN(tn) == stirshaken.CanonicalTN(p.Orig.TN)
	}) {
		return fmt.Errorf("identity binding: orig.tn=%q matches neither P-Asserted-Identity nor From %v", p.Orig.TN, candidates)
	}

	wantDest := stirTN(to.Address.User)
	if !isE164(wantDest) {
		return fmt.Errorf("identity binding: To user %q is not a valid E.164 number", to.Address.User)
	}
	if len(p.Dest.TN) == 0 {
		return errors.New("identity binding: PASSporT dest.tn is empty")
	}
	for _, d := range p.Dest.TN {
		if !isE164Claim(d) {
			return fmt.Errorf("identity binding: dest.tn entry %q is not a valid E.164 number", d)
		}
		if stirshaken.CanonicalTN(d) == stirshaken.CanonicalTN(wantDest) {
			return nil
		}
	}
	return fmt.Errorf("identity binding: dest.tn=%v does not contain To user %q", p.Dest.TN, wantDest)
}

// isE164 returns true if s is a syntactically valid E.164 number:
// a leading "+" followed by 1..15 decimal digits, with no other
// characters allowed. ITU-T E.164 §1.1 caps the length at 15 digits.
func isE164(s string) bool {
	if len(s) < 2 || len(s) > 16 || s[0] != '+' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// assertedTNs are the E.164 numbers in req's P-Asserted-Identity values,
// at most two (RFC 3325 §9.1: one sip or sips URI and one tel URI), in
// header order.
func assertedTNs(req *sip.Request) []string {
	var tns []string
	for _, h := range req.GetHeaders("P-Asserted-Identity") {
		for _, v := range splitHeaderValues(h.Value()) {
			var u sip.Uri
			if _, err := sip.ParseAddressValue(v, &u, nil); err != nil {
				continue
			}
			var tn string
			switch u.Scheme {
			case "sip", "sips":
				tn = u.User
			case "tel":
				tn = u.Host
			default:
				continue
			}
			if tn = "+" + stirshaken.CanonicalTN(tn); isE164(tn) && len(tns) < 2 {
				tns = append(tns, tn)
			}
		}
	}
	return tns
}

// splitHeaderValues splits a header's comma-separated values, leaving
// commas inside quoted strings (with their \-escapes) or angle brackets
// alone.
func splitHeaderValues(v string) []string {
	var out []string
	quoted, bracketed, escaped, start := false, false, false, 0
	for i, c := range v {
		switch {
		case escaped:
			escaped = false
		case c == '\\' && quoted:
			escaped = true
		case c == '"':
			quoted = !quoted
		case c == '<' && !quoted:
			bracketed = true
		case c == '>' && !quoted:
			bracketed = false
		case c == ',' && !quoted && !bracketed:
			out = append(out, strings.TrimSpace(v[start:i]))
			start = i + 1
		}
	}
	return append(out, strings.TrimSpace(v[start:]))
}

// isE164Claim reports whether a "tn" claim, in either form, is an E.164
// number.
func isE164Claim(tn string) bool { return isE164("+" + stirshaken.CanonicalTN(tn)) }

// stirTN normalizes a SIP user portion into an E.164-style "tn" claim
// value. If the value already starts with "+" it is left alone; if it
// is otherwise all digits it gets a leading "+". Non-numeric users
// (e.g. "alice") pass through verbatim — RFC 8225 §5.2.1 allows any
// string in the "tn" claim and verifiers compare it to From/To.
func stirTN(user string) string {
	if user == "" {
		return ""
	}
	if user[0] == '+' {
		return user
	}
	allDigits := true
	for _, r := range user {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return "+" + user
	}
	return user
}
