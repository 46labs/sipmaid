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

// EvaluateSDP evaluates an assertion rule against a raw SDP body: its audio
// section with the session-level attributes in force for it (package sdp),
// except `video`, which reads the first video section.
func EvaluateSDP(rule types.AssertRule, body []byte) Result {
	if len(body) == 0 {
		return fail(rule, "", "no SDP body")
	}
	if !Supported(rule) {
		return unsupported(rule)
	}

	switch rule.Subject {
	case "crypto":
		return sdpCrypto(rule, body)
	case "direction":
		return sdpDirection(rule, body)
	case "rtcp-mux":
		return sdpAttributePresence(rule, body, "a=rtcp-mux")
	case "codec":
		return sdpCodec(rule, body)
	case "telephone-event":
		return sdpTelephoneEvent(rule, body)
	case "cn":
		return sdpCN(rule, body)
	case "ice-ufrag":
		return sdpAttributePresence(rule, body, "a=ice-ufrag:")
	case "ice-pwd":
		return sdpAttributePresence(rule, body, "a=ice-pwd:")
	case "candidate":
		return sdpAttributePresence(rule, body, "a=candidate:")
	case "ice-lite":
		// Valueless (RFC 8839 §5.3): the exact line only.
		switch has := sdp.Has(body, "a=ice-lite"); {
		case rule.Operator == types.AssertPresent && has:
			return pass(rule, "a=ice-lite")
		case rule.Operator == types.AssertAbsent && !has:
			return pass(rule, "")
		case has:
			return fail(rule, "a=ice-lite", "a=ice-lite present but expected absent")
		default:
			return fail(rule, "", "a=ice-lite not present")
		}
	case "profile":
		return sdpProfile(rule, body)
	case "video":
		return sdpVideo(rule, body)
	case "media", "origin":
		return fail(rule, "", fmt.Sprintf("@assert.sdp.%s compares with the dialog's earlier SDP; the runner evaluates it", rule.Subject))
	default:
		return fail(rule, "", fmt.Sprintf("unsupported SDP subject %q", rule.Subject))
	}
}

// sdpCrypto checks a=crypto: lines for the suite in rule.Value.
func sdpCrypto(rule types.AssertRule, body []byte) Result {
	if rule.Operator == types.AssertFormat {
		return sdpCryptoFormat(rule, body)
	}
	for _, c := range sdp.Cryptos(body) {
		switch rule.Operator {
		case types.AssertEquals:
			if c.Suite == rule.Value {
				return pass(rule, c.Suite)
			}
		case types.AssertContains:
			if strings.Contains(c.Suite, rule.Value) {
				return pass(rule, c.Suite)
			}
		case types.AssertPresent:
			return pass(rule, c.Suite)
		case types.AssertAbsent:
			return fail(rule, c.Suite, "a=crypto: present but expected absent")
		}
	}
	switch rule.Operator {
	case types.AssertAbsent:
		return pass(rule, "")
	case types.AssertPresent:
		return fail(rule, "", "a=crypto: not present")
	default:
		return fail(rule, "", fmt.Sprintf("crypto suite %q not found", rule.Value))
	}
}

// CryptoFormats are the values @assert.sdp.crypto format takes.
var CryptoFormats = []string{"rfc4568", "rfc4568 lifetime"}

var (
	cryptoTag      = regexp.MustCompile(`^[0-9]{1,9}$`)
	cryptoLifetime = regexp.MustCompile(`^(2\^)?[0-9]+$`)
	cryptoMKI      = regexp.MustCompile(`^[0-9]+:([0-9]{1,3})$`)
)

// sdpCryptoFormat checks every a=crypto line against RFC 4568 §9.2.
func sdpCryptoFormat(rule types.AssertRule, body []byte) Result {
	if err := CheckPattern(rule); err != nil {
		return fail(rule, "", err.Error())
	}
	n := 0
	for _, l := range sdp.Scope(body) {
		attr, ok := strings.CutPrefix(l, "a=crypto:")
		if !ok {
			continue
		}
		n++
		if err := checkCryptoLine(attr, rule.Value == "rfc4568 lifetime"); err != nil {
			return fail(rule, l, err.Error())
		}
	}
	if n == 0 {
		return fail(rule, "", "a=crypto: not present")
	}
	return pass(rule, fmt.Sprintf("%d crypto line(s)", n))
}

func checkCryptoLine(attr string, wantLifetime bool) error {
	f := strings.Fields(attr)
	if len(f) < 3 {
		return errors.New("a=crypto needs a tag, a suite and key params")
	}
	if !cryptoTag.MatchString(f[0]) {
		return fmt.Errorf("tag %q is not 1-9 digits", f[0])
	}
	suite, ok := sdp.Suites[f[1]]
	if !ok {
		return fmt.Errorf("unknown crypto suite %q", f[1])
	}
	size := suite.KeyLen + suite.SaltLen
	for param := range strings.SplitSeq(f[2], ";") {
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

// sdpDirection reads the audio section's direction, sendrecv when neither it
// nor the session has one (RFC 8866 §6.7).
func sdpDirection(rule types.AssertRule, body []byte) Result {
	actual := sdp.Direction(body)
	switch rule.Operator {
	case types.AssertEquals:
		if actual == rule.Value {
			return pass(rule, actual)
		}
		return fail(rule, actual, fmt.Sprintf("expected direction %q, got %q", rule.Value, actual))
	case types.AssertPresent:
		return pass(rule, actual)
	default:
		return fail(rule, "", fmt.Sprintf("unsupported operator %q for direction", rule.Operator))
	}
}

// sdpAttributePresence checks whether an attribute prefix exists in the
// lines in force for the audio section.
func sdpAttributePresence(rule types.AssertRule, body []byte, prefix string) Result {
	for _, l := range sdp.Scope(body) {
		if strings.HasPrefix(l, prefix) || l == strings.TrimRight(prefix, ":") {
			switch rule.Operator {
			case types.AssertPresent:
				return pass(rule, l)
			case types.AssertAbsent:
				return fail(rule, l, fmt.Sprintf("%q present but expected absent", prefix))
			}
		}
	}
	switch rule.Operator {
	case types.AssertAbsent:
		return pass(rule, "")
	case types.AssertPresent:
		return fail(rule, "", fmt.Sprintf("%q not present", prefix))
	default:
		return fail(rule, "", fmt.Sprintf("unsupported operator %q for attribute %q", rule.Operator, prefix))
	}
}

// sdpCodec reads the audio section's encoding names, static types by their
// RFC 3551 names, and checks contains/absent in any case.
func sdpCodec(rule types.AssertRule, body []byte) Result {
	var codecs []string
	has := false
	for _, f := range sdp.Formats(body) {
		if f.Name == "" {
			continue
		}
		codecs = append(codecs, f.Name)
		has = has || f.Is(rule.Value)
	}
	actual := strings.Join(codecs, ", ")

	switch rule.Operator {
	case types.AssertContains:
		if has {
			return pass(rule, actual)
		}
		return fail(rule, actual, fmt.Sprintf("codec %q not found", rule.Value))

	case types.AssertAbsent:
		if has {
			return fail(rule, actual, fmt.Sprintf("codec %q present but expected absent", rule.Value))
		}
		return pass(rule, actual)

	case types.AssertPresent:
		if len(codecs) > 0 {
			return pass(rule, actual)
		}
		return fail(rule, "", "no codecs found in SDP")

	default:
		return fail(rule, "", fmt.Sprintf("unsupported operator %q for codec", rule.Operator))
	}
}

// sdpTelephoneEvent finds the audio section's telephone-event type and
// checks it against rule.Value, a payload type or a range such as 96-127.
func sdpTelephoneEvent(rule types.AssertRule, body []byte) Result {
	i := slices.IndexFunc(sdp.Formats(body), func(f sdp.Format) bool { return f.Is("telephone-event") })
	if i < 0 {
		if rule.Operator == types.AssertAbsent {
			return pass(rule, "")
		}
		return fail(rule, "", "telephone-event not found in SDP")
	}
	pt := int(sdp.Formats(body)[i].PT)
	actual := strconv.Itoa(pt)

	switch rule.Operator {
	case types.AssertRange:
		lo, hi, err := parseRange(rule.Value)
		if err != nil {
			return fail(rule, "", fmt.Sprintf("invalid range %q: %v", rule.Value, err))
		}
		if pt >= lo && pt <= hi {
			return pass(rule, actual)
		}
		return fail(rule, actual, fmt.Sprintf("telephone-event payload type %d not in range %s", pt, rule.Value))
	case types.AssertPresent:
		return pass(rule, actual)
	case types.AssertEquals:
		if actual == rule.Value {
			return pass(rule, actual)
		}
		return fail(rule, actual, fmt.Sprintf("expected payload type %q, got %q", rule.Value, actual))
	default: // AssertAbsent
		return fail(rule, actual, "telephone-event present but expected absent")
	}
}

// sdpCN checks for comfort noise: a CN format in the audio section.
func sdpCN(rule types.AssertRule, body []byte) Result {
	if i := slices.IndexFunc(sdp.Formats(body), func(f sdp.Format) bool { return f.Is("CN") }); i >= 0 {
		line := sdp.Formats(body)[i].Rtpmap()
		switch rule.Operator {
		case types.AssertPresent:
			return pass(rule, line)
		case types.AssertAbsent:
			return fail(rule, line, "CN (comfort noise) present but expected absent")
		}
	}
	switch rule.Operator {
	case types.AssertAbsent:
		return pass(rule, "")
	case types.AssertPresent:
		return fail(rule, "", "CN (comfort noise) not found in SDP")
	default:
		return fail(rule, "", fmt.Sprintf("unsupported operator %q for cn", rule.Operator))
	}
}

// sdpProfile reads the audio section's transport profile (RTP/AVP, RTP/SAVP).
func sdpProfile(rule types.AssertRule, body []byte) Result {
	_, sections := sdp.Split(body)
	audio, ok := sdp.Audio(sections)
	profile := audio.Proto()
	if !ok || profile == "" {
		return fail(rule, "", "no m= line found in SDP")
	}
	switch rule.Operator {
	case types.AssertEquals:
		if profile == rule.Value {
			return pass(rule, profile)
		}
		return fail(rule, profile, fmt.Sprintf("expected profile %q, got %q", rule.Value, profile))
	case types.AssertPresent:
		return pass(rule, profile)
	case types.AssertContains:
		if strings.Contains(profile, rule.Value) {
			return pass(rule, profile)
		}
		return fail(rule, profile, fmt.Sprintf("profile %q does not contain %q", profile, rule.Value))
	default:
		return fail(rule, "", fmt.Sprintf("unsupported operator %q for profile", rule.Operator))
	}
}

// sdpVideo reads the first m=video line: present, absent, or `declined` for
// a section answered with port 0 (RFC 3264 §6).
func sdpVideo(rule types.AssertRule, body []byte) Result {
	_, sections := sdp.Split(body)
	i := slices.IndexFunc(sections, func(s sdp.Section) bool { return s.Media() == "video" })
	if i < 0 {
		if rule.Operator == types.AssertAbsent {
			return pass(rule, "")
		}
		return fail(rule, "", "no m=video line found in SDP")
	}
	video := sections[i]
	line := "m=" + video.Line
	switch rule.Operator {
	case types.AssertPresent:
		return pass(rule, line)
	case types.AssertAbsent:
		return fail(rule, line, "m=video present but expected absent")
	default: // AssertEquals
		switch {
		case rule.Value != "declined":
			return fail(rule, "", fmt.Sprintf("unsupported video value %q (declined)", rule.Value))
		case video.Port() == "0":
			return pass(rule, line)
		default:
			return fail(rule, line, "video section not declined, port "+video.Port())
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
