package assert

import (
	"slices"
	"strings"

	"github.com/46labs/sipmaid/pkg/types"
)

var headerOps = []types.AssertOp{types.AssertPresent, types.AssertAbsent, types.AssertEquals, types.AssertContains, types.AssertMatches, types.AssertFormat}

// supportedOps lists the operators each domain and subject evaluates. The
// agreement test holds it to the evaluators. An empty subject key covers a
// domain whose subject is free (a header name).
var supportedOps = map[types.AssertDomain]map[string][]types.AssertOp{
	types.AssertHeader: {"": headerOps},
	types.AssertRURI:   {"": headerOps},
	types.AssertAllow:  {"": {types.AssertContains, types.AssertAbsent}},
	types.AssertBody: {
		"type":    {types.AssertEquals, types.AssertContains, types.AssertPresent},
		"content": {types.AssertEquals, types.AssertContains, types.AssertAbsent, types.AssertMatches},
	},
	types.AssertSDP: {
		"crypto":          {types.AssertEquals, types.AssertContains, types.AssertPresent, types.AssertAbsent},
		"direction":       {types.AssertEquals, types.AssertPresent},
		"rtcp-mux":        {types.AssertPresent, types.AssertAbsent},
		"codec":           {types.AssertContains, types.AssertAbsent, types.AssertPresent},
		"telephone-event": {types.AssertRange, types.AssertPresent, types.AssertEquals, types.AssertAbsent},
		"cn":              {types.AssertPresent, types.AssertAbsent},
		"ice-ufrag":       {types.AssertPresent, types.AssertAbsent},
		"ice-pwd":         {types.AssertPresent, types.AssertAbsent},
		"candidate":       {types.AssertPresent, types.AssertAbsent},
		"profile":         {types.AssertEquals, types.AssertPresent, types.AssertContains},
		"video":           {types.AssertPresent, types.AssertAbsent, types.AssertEquals},
	},
	types.AssertTLS: {
		"version": {types.AssertEquals, types.AssertRange},
		"cipher":  {types.AssertEquals, types.AssertContains},
		"sni":     {types.AssertEquals, types.AssertContains, types.AssertMatches},
	},
	types.AssertIdentity: {
		"verified":    {types.AssertEquals, types.AssertPresent},
		"attestation": {types.AssertEquals, types.AssertPresent},
		"origid":      {types.AssertEquals, types.AssertPresent, types.AssertMatches},
	},
}

var (
	partsOps       = []types.AssertOp{types.AssertCount}
	partHeaderOps  = []types.AssertOp{types.AssertPresent, types.AssertAbsent, types.AssertEquals, types.AssertContains, types.AssertMatches}
	partContentOps = append([]types.AssertOp{types.AssertCount}, partHeaderOps...)
)

// SupportedOps returns the operators rule's domain and subject evaluate, and
// whether they are known here. Media, copies and unknown subjects are not;
// their evaluators report their own errors.
func SupportedOps(rule types.AssertRule) ([]types.AssertOp, bool) {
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

// Supported reports whether rule's operator is one its subject evaluates;
// true when the subject is not covered by SupportedOps.
func Supported(rule types.AssertRule) bool {
	ops, ok := SupportedOps(rule)
	return !ok || slices.Contains(ops, rule.Operator)
}
