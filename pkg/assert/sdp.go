package assert

import (
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/types"
)

// EvaluateSDP evaluates an assertion rule against a raw SDP body.
// SDP is parsed line-by-line; no external SDP library is used.
func EvaluateSDP(rule types.AssertRule, sdpBody []byte) Result {
	if len(sdpBody) == 0 {
		return Result{Rule: rule, Passed: false, Error: "no SDP body"}
	}
	if !Supported(rule) {
		return unsupported(rule)
	}

	lines := splitSDPLines(sdpBody)

	switch rule.Subject {
	case "crypto":
		return sdpCrypto(rule, lines)
	case "direction":
		return sdpDirection(rule, sdpBody)
	case "rtcp-mux":
		return sdpAttributePresence(rule, lines, "a=rtcp-mux")
	case "codec":
		return sdpCodec(rule, lines)
	case "telephone-event":
		return sdpTelephoneEvent(rule, lines)
	case "cn":
		return sdpCN(rule, lines)
	case "ice-ufrag":
		return sdpAttributePresence(rule, lines, "a=ice-ufrag:")
	case "ice-pwd":
		return sdpAttributePresence(rule, lines, "a=ice-pwd:")
	case "candidate":
		return sdpAttributePresence(rule, lines, "a=candidate:")
	case "profile":
		return sdpProfile(rule, lines)
	case "video":
		return sdpVideo(rule, sdpBody)
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported SDP subject %q", rule.Subject)}
	}
}

func splitSDPLines(body []byte) []string {
	raw := strings.Split(string(body), "\n")
	lines := make([]string, 0, len(raw))
	for _, l := range raw {
		trimmed := strings.TrimRight(l, "\r")
		lines = append(lines, trimmed)
	}
	return lines
}

// sdpCrypto checks a=crypto: lines for the suite in rule.Value.
func sdpCrypto(rule types.AssertRule, lines []string) Result {
	if rule.Operator == types.AssertFormat {
		return sdpCryptoFormat(rule, lines)
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "a=crypto:") {
			continue
		}
		// format: a=crypto:<tag> <suite> <key-params>
		parts := strings.Fields(l)
		if len(parts) < 2 {
			continue
		}
		suite := parts[1]
		switch rule.Operator {
		case types.AssertEquals:
			if suite == rule.Value {
				return Result{Rule: rule, Passed: true, Actual: suite}
			}
		case types.AssertContains:
			if strings.Contains(suite, rule.Value) {
				return Result{Rule: rule, Passed: true, Actual: suite}
			}
		case types.AssertPresent:
			return Result{Rule: rule, Passed: true, Actual: suite}
		case types.AssertAbsent:
			return Result{Rule: rule, Passed: false, Actual: suite, Error: "a=crypto: present but expected absent"}
		}
	}
	switch rule.Operator {
	case types.AssertAbsent:
		return Result{Rule: rule, Passed: true}
	case types.AssertPresent:
		return Result{Rule: rule, Passed: false, Error: "a=crypto: not present"}
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("crypto suite %q not found", rule.Value)}
	}
}

// srtpKeySalt is each SDES suite's master key plus salt length in bytes
// (RFC 4568 §6.2, RFC 6188, RFC 7714).
var srtpKeySalt = map[string]int{
	"AES_CM_128_HMAC_SHA1_80": 30, "AES_CM_128_HMAC_SHA1_32": 30, "F8_128_HMAC_SHA1_80": 30,
	"AES_192_CM_HMAC_SHA1_80": 38, "AES_192_CM_HMAC_SHA1_32": 38,
	"AES_256_CM_HMAC_SHA1_80": 46, "AES_256_CM_HMAC_SHA1_32": 46,
	"AEAD_AES_128_GCM": 28, "AEAD_AES_256_GCM": 44,
}

// CryptoFormats are the values @assert.sdp.crypto format takes.
var CryptoFormats = []string{"rfc4568", "rfc4568 lifetime"}

var (
	cryptoTag      = regexp.MustCompile(`^[0-9]{1,9}$`)
	cryptoLifetime = regexp.MustCompile(`^(2\^)?[0-9]+$`)
	cryptoMKI      = regexp.MustCompile(`^[0-9]+:([0-9]{1,3})$`)
)

// sdpCryptoFormat checks every a=crypto line against RFC 4568 §9.2.
func sdpCryptoFormat(rule types.AssertRule, lines []string) Result {
	if err := CheckPattern(rule); err != nil {
		return Result{Rule: rule, Error: err.Error()}
	}
	n := 0
	for _, l := range lines {
		attr, ok := strings.CutPrefix(l, "a=crypto:")
		if !ok {
			continue
		}
		n++
		if err := checkCryptoLine(attr, rule.Value == "rfc4568 lifetime"); err != nil {
			return Result{Rule: rule, Actual: l, Error: err.Error()}
		}
	}
	if n == 0 {
		return Result{Rule: rule, Error: "a=crypto: not present"}
	}
	return Result{Rule: rule, Passed: true, Actual: fmt.Sprintf("%d crypto line(s)", n)}
}

func checkCryptoLine(attr string, wantLifetime bool) error {
	f := strings.Fields(attr)
	if len(f) < 3 {
		return errors.New("a=crypto needs a tag, a suite and key params")
	}
	if !cryptoTag.MatchString(f[0]) {
		return fmt.Errorf("tag %q is not 1-9 digits", f[0])
	}
	size, ok := srtpKeySalt[f[1]]
	if !ok {
		return fmt.Errorf("unknown crypto suite %q", f[1])
	}
	for _, param := range strings.Split(f[2], ";") {
		info, ok := strings.CutPrefix(param, "inline:")
		if !ok {
			return fmt.Errorf("key param %q has no inline: prefix", param)
		}
		key, rest, found := strings.Cut(info, "|")
		raw, err := base64.StdEncoding.Strict().DecodeString(key)
		if err != nil {
			return fmt.Errorf("key %q is not base64", key)
		}
		if len(raw) != size {
			return fmt.Errorf("key decodes to %d bytes, %s needs %d", len(raw), f[1], size)
		}
		var extra []string
		if found {
			extra = strings.Split(rest, "|")
		}
		if len(extra) > 2 {
			return fmt.Errorf("key param %q has more than a lifetime and an MKI", param)
		}
		lifetime := false
		for i, e := range extra {
			if m := cryptoMKI.FindStringSubmatch(e); m != nil && i == len(extra)-1 {
				if l, _ := strconv.Atoi(m[1]); l < 1 || l > 128 {
					return fmt.Errorf("MKI length %s is not 1-128", m[1])
				}
				continue
			}
			if i > 0 || !cryptoLifetime.MatchString(e) {
				return fmt.Errorf("%q is neither a lifetime nor an MKI", e)
			}
			lifetime = true
		}
		if wantLifetime && !lifetime {
			return fmt.Errorf("key param %q has no lifetime", param)
		}
	}
	return nil
}

// sdpDirection reads the first audio section's direction attribute, with the
// session level as its default and sendrecv when neither has one (RFC 4566).
func sdpDirection(rule types.AssertRule, body []byte) Result {
	directions := []string{"sendrecv", "sendonly", "recvonly", "inactive"}
	session, sections := sdp.Split(body)
	scope := session
	if i := slices.IndexFunc(sections, func(s sdp.Section) bool { return s.Media() == "audio" }); i >= 0 {
		scope = slices.Concat(session, sections[i].Attrs)
	}
	actual := "sendrecv"
	for _, l := range scope {
		if d, ok := strings.CutPrefix(l, "a="); ok && slices.Contains(directions, d) {
			actual = d
		}
	}
	switch rule.Operator {
	case types.AssertEquals:
		if actual == rule.Value {
			return Result{Rule: rule, Passed: true, Actual: actual}
		}
		return Result{Rule: rule, Passed: false, Actual: actual, Error: fmt.Sprintf("expected direction %q, got %q", rule.Value, actual)}
	case types.AssertPresent:
		return Result{Rule: rule, Passed: true, Actual: actual}
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for direction", rule.Operator)}
	}
}

// sdpAttributePresence checks whether an attribute prefix exists in the SDP lines.
func sdpAttributePresence(rule types.AssertRule, lines []string, prefix string) Result {
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) || l == strings.TrimRight(prefix, ":") {
			switch rule.Operator {
			case types.AssertPresent:
				return Result{Rule: rule, Passed: true, Actual: l}
			case types.AssertAbsent:
				return Result{Rule: rule, Passed: false, Actual: l, Error: fmt.Sprintf("%q present but expected absent", prefix)}
			}
		}
	}
	switch rule.Operator {
	case types.AssertAbsent:
		return Result{Rule: rule, Passed: true}
	case types.AssertPresent:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("%q not present", prefix)}
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for attribute %q", rule.Operator, prefix)}
	}
}

// sdpCodec extracts codec names from a=rtpmap: lines and checks contains/absent.
func sdpCodec(rule types.AssertRule, lines []string) Result {
	var codecs []string
	for _, l := range lines {
		if !strings.HasPrefix(l, "a=rtpmap:") {
			continue
		}
		// format: a=rtpmap:<payload> <encoding>/<clock>[/<channels>]
		rest := strings.TrimPrefix(l, "a=rtpmap:")
		parts := strings.Fields(rest)
		if len(parts) < 2 {
			continue
		}
		name := strings.SplitN(parts[1], "/", 2)[0]
		codecs = append(codecs, name)
	}

	switch rule.Operator {
	case types.AssertContains:
		for _, c := range codecs {
			if c == rule.Value {
				return Result{Rule: rule, Passed: true, Actual: strings.Join(codecs, ", ")}
			}
		}
		return Result{Rule: rule, Passed: false, Actual: strings.Join(codecs, ", "), Error: fmt.Sprintf("codec %q not found", rule.Value)}

	case types.AssertAbsent:
		for _, c := range codecs {
			if c == rule.Value {
				return Result{Rule: rule, Passed: false, Actual: strings.Join(codecs, ", "), Error: fmt.Sprintf("codec %q present but expected absent", rule.Value)}
			}
		}
		return Result{Rule: rule, Passed: true, Actual: strings.Join(codecs, ", ")}

	case types.AssertPresent:
		if len(codecs) > 0 {
			return Result{Rule: rule, Passed: true, Actual: strings.Join(codecs, ", ")}
		}
		return Result{Rule: rule, Passed: false, Error: "no codecs found in SDP"}

	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for codec", rule.Operator)}
	}
}

// sdpTelephoneEvent finds a=rtpmap:N telephone-event/... and checks N is within the given range.
// rule.Value format: "96-127"
func sdpTelephoneEvent(rule types.AssertRule, lines []string) Result {
	for _, l := range lines {
		if !strings.HasPrefix(l, "a=rtpmap:") {
			continue
		}
		rest := strings.TrimPrefix(l, "a=rtpmap:")
		parts := strings.Fields(rest)
		if len(parts) < 2 {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(parts[1]), "telephone-event/") {
			continue
		}
		pt, err := strconv.Atoi(parts[0])
		if err != nil {
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("invalid payload type %q", parts[0])}
		}
		actual := strconv.Itoa(pt)

		switch rule.Operator {
		case types.AssertRange:
			lo, hi, err := parseRange(rule.Value)
			if err != nil {
				return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("invalid range %q: %v", rule.Value, err)}
			}
			if pt >= lo && pt <= hi {
				return Result{Rule: rule, Passed: true, Actual: actual}
			}
			return Result{Rule: rule, Passed: false, Actual: actual, Error: fmt.Sprintf("telephone-event payload type %d not in range %s", pt, rule.Value)}
		case types.AssertPresent:
			return Result{Rule: rule, Passed: true, Actual: actual}
		case types.AssertEquals:
			if actual == rule.Value {
				return Result{Rule: rule, Passed: true, Actual: actual}
			}
			return Result{Rule: rule, Passed: false, Actual: actual, Error: fmt.Sprintf("expected payload type %q, got %q", rule.Value, actual)}
		default: // AssertAbsent
			return Result{Rule: rule, Passed: false, Actual: actual, Error: "telephone-event present but expected absent"}
		}
	}
	if rule.Operator == types.AssertAbsent {
		return Result{Rule: rule, Passed: true}
	}
	return Result{Rule: rule, Passed: false, Error: "telephone-event not found in SDP"}
}

// sdpCN checks for comfort noise via a=rtpmap:13 CN/ line.
func sdpCN(rule types.AssertRule, lines []string) Result {
	for _, l := range lines {
		if !strings.HasPrefix(l, "a=rtpmap:") {
			continue
		}
		rest := strings.TrimPrefix(l, "a=rtpmap:")
		parts := strings.Fields(rest)
		if len(parts) < 2 {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(parts[1]), "CN/") {
			switch rule.Operator {
			case types.AssertPresent:
				return Result{Rule: rule, Passed: true, Actual: l}
			case types.AssertAbsent:
				return Result{Rule: rule, Passed: false, Actual: l, Error: "CN (comfort noise) present but expected absent"}
			}
		}
	}
	switch rule.Operator {
	case types.AssertAbsent:
		return Result{Rule: rule, Passed: true}
	case types.AssertPresent:
		return Result{Rule: rule, Passed: false, Error: "CN (comfort noise) not found in SDP"}
	default:
		return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for cn", rule.Operator)}
	}
}

// sdpProfile extracts the media profile from the m= line (e.g. RTP/AVP, RTP/SAVP).
func sdpProfile(rule types.AssertRule, lines []string) Result {
	for _, l := range lines {
		if !strings.HasPrefix(l, "m=") {
			continue
		}
		// format: m=<media> <port> <proto> <fmt list>
		parts := strings.Fields(l)
		if len(parts) < 3 {
			continue
		}
		profile := parts[2]
		switch rule.Operator {
		case types.AssertEquals:
			if profile == rule.Value {
				return Result{Rule: rule, Passed: true, Actual: profile}
			}
			return Result{Rule: rule, Passed: false, Actual: profile, Error: fmt.Sprintf("expected profile %q, got %q", rule.Value, profile)}
		case types.AssertPresent:
			return Result{Rule: rule, Passed: true, Actual: profile}
		case types.AssertContains:
			if strings.Contains(profile, rule.Value) {
				return Result{Rule: rule, Passed: true, Actual: profile}
			}
			return Result{Rule: rule, Passed: false, Actual: profile, Error: fmt.Sprintf("profile %q does not contain %q", profile, rule.Value)}
		default:
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported operator %q for profile", rule.Operator)}
		}
	}
	return Result{Rule: rule, Passed: false, Error: "no m= line found in SDP"}
}

// sdpVideo reads the first m=video line: present, absent, or `declined` for
// a section answered with port 0 (RFC 3264 §6).
func sdpVideo(rule types.AssertRule, body []byte) Result {
	_, sections := sdp.Split(body)
	i := slices.IndexFunc(sections, func(s sdp.Section) bool { return s.Media() == "video" })
	if i < 0 {
		if rule.Operator == types.AssertAbsent {
			return Result{Rule: rule, Passed: true}
		}
		return Result{Rule: rule, Passed: false, Error: "no m=video line found in SDP"}
	}
	video := sections[i]
	line := "m=" + video.Line
	switch rule.Operator {
	case types.AssertPresent:
		return Result{Rule: rule, Passed: true, Actual: line}
	case types.AssertAbsent:
		return Result{Rule: rule, Passed: false, Actual: line, Error: "m=video present but expected absent"}
	default: // AssertEquals
		switch {
		case rule.Value != "declined":
			return Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unsupported video value %q (declined)", rule.Value)}
		case video.Port() == "0":
			return Result{Rule: rule, Passed: true, Actual: line}
		default:
			return Result{Rule: rule, Passed: false, Actual: line, Error: "video section not declined, port " + video.Port()}
		}
	}
}

// parseRange parses a range string like "96-127" into lo and hi integers.
func parseRange(s string) (int, int, error) {
	parts := strings.SplitN(s, "-", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("expected format lo-hi, got %q", s)
	}
	lo, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil {
		return 0, 0, fmt.Errorf("invalid lower bound %q: %w", parts[0], err)
	}
	hi, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return 0, 0, fmt.Errorf("invalid upper bound %q: %w", parts[1], err)
	}
	return lo, hi, nil
}
