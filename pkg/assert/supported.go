package assert

import (
	"fmt"
	"slices"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

var (
	ruriOps  = []types.AssertOp{types.AssertPresent, types.AssertAbsent, types.AssertEquals, types.AssertContains, types.AssertMatches, types.AssertFormat}
	countOps = append(slices.Clone(ruriOps), types.AssertCount)
	// excludes reads every value already, so it takes no selector.
	headerOps = append(slices.Clone(countOps), types.AssertExcludes)
)

// supportedOps lists the operators each domain and subject evaluates; an
// empty subject key covers a free subject (a header name).
var supportedOps = map[types.AssertDomain]map[string][]types.AssertOp{
	types.AssertHeader: {"": headerOps},
	types.AssertRURI:   {"": ruriOps},
	types.AssertAllow:  {"": {types.AssertContains, types.AssertAbsent}},
	types.AssertReason: {"": {types.AssertEquals, types.AssertContains, types.AssertMatches, types.AssertFormat}},
	types.AssertBody: {
		"type":    {types.AssertEquals, types.AssertContains, types.AssertPresent},
		"content": {types.AssertEquals, types.AssertContains, types.AssertAbsent, types.AssertMatches},
	},
	types.AssertSDP: {
		"crypto":          {types.AssertEquals, types.AssertContains, types.AssertPresent, types.AssertAbsent, types.AssertFormat},
		"direction":       {types.AssertEquals, types.AssertPresent},
		"rtcp-mux":        {types.AssertPresent, types.AssertAbsent},
		"codec":           {types.AssertContains, types.AssertAbsent, types.AssertPresent},
		"telephone-event": {types.AssertRange, types.AssertPresent, types.AssertEquals, types.AssertAbsent},
		"cn":              {types.AssertPresent, types.AssertAbsent},
		"ice-ufrag":       {types.AssertPresent, types.AssertAbsent},
		"ice-pwd":         {types.AssertPresent, types.AssertAbsent},
		"candidate":       {types.AssertPresent, types.AssertAbsent},
		"ice-lite":        {types.AssertPresent, types.AssertAbsent},
		"profile":         {types.AssertEquals, types.AssertPresent, types.AssertContains},
		"video":           {types.AssertPresent, types.AssertAbsent, types.AssertEquals},
		"media":           {types.AssertStable},
		"origin":          {types.AssertSame, types.AssertNext},
	},
	types.AssertTLS: {
		"version":        {types.AssertEquals, types.AssertRange},
		"cipher":         {types.AssertEquals, types.AssertContains},
		"sni":            {types.AssertEquals, types.AssertContains, types.AssertMatches},
		"cert_valid_for": {types.AssertEquals},
		"cert_names":     {types.AssertContains, types.AssertExcludes},
	},
	types.AssertIdentity: {
		"verified":    {types.AssertEquals, types.AssertPresent},
		"attestation": {types.AssertEquals, types.AssertPresent},
		"origid":      {types.AssertEquals, types.AssertPresent, types.AssertMatches},
		"spc":         {types.AssertEquals, types.AssertPresent, types.AssertMatches},
	},
}

var (
	partsOps       = []types.AssertOp{types.AssertCount}
	partHeaderOps  = []types.AssertOp{types.AssertPresent, types.AssertAbsent, types.AssertEquals, types.AssertContains, types.AssertMatches}
	partContentOps = append([]types.AssertOp{types.AssertCount}, partHeaderOps...)
)

// SupportedOps returns the operators rule's subject evaluates, and whether
// the subject is listed (media, copies and unknown subjects are not).
func SupportedOps(rule types.AssertRule) ([]types.AssertOp, bool) {
	if rule.Domain == types.AssertHeader {
		if hs, err := parseHeaderSubject(rule.Subject); err == nil && hs.hasSelectorOrPart() {
			if hs.sel == "*" && hs.part == "" {
				return countOps, true // X-A.B[*] count N
			}
			return ruriOps, true
		}
	}
	if rule.Domain == types.AssertBody {
		switch {
		case rule.Subject == "parts":
			return partsOps, true
		case rule.Selector != "" && strings.HasPrefix(rule.Subject, headerSubjectPrefix):
			return partHeaderOps, true
		case rule.Selector != "":
			return partContentOps, true
		}
	}
	subjects, ok := supportedOps[rule.Domain]
	if !ok {
		return nil, false
	}
	if ops, ok := subjects[""]; ok {
		return ops, true
	}
	ops, ok := subjects[rule.Subject]
	return ops, ok
}

func unsupported(rule types.AssertRule) Result {
	return fail(rule, "", fmt.Sprintf("unsupported operator %q for %s %s", rule.Operator, rule.Domain, rule.Subject))
}

// Supported reports whether rule's operator is one its subject evaluates;
// true when the subject is not covered by SupportedOps.
func Supported(rule types.AssertRule) bool {
	ops, ok := SupportedOps(rule)
	return !ok || slices.Contains(ops, rule.Operator)
}
