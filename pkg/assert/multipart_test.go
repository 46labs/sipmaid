package assert

import (
	"strings"
	"testing"

	"github.com/46labs/sipmaid/pkg/sipmime"
	"github.com/46labs/sipmaid/pkg/types"
)

const testSDP = "v=0\r\no=- 1 1 IN IP4 10.0.0.1\r\ns=-\r\nt=0 0\r\nm=audio 4000 RTP/AVP 0 8\r\na=rtpmap:0 PCMU/8000\r\na=sendrecv\r\n"

const testPIDF = `<?xml version="1.0"?><presence xmlns="urn:ietf:params:xml:ns:pidf">` +
	`<civicAddress><country>US</country></civicAddress></presence>`

func buildBody(t *testing.T, parts []sipmime.Part) (string, []byte) {
	t.Helper()
	body, ct, err := sipmime.Assemble(parts)
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	return ct, body
}

func ng911Body(t *testing.T) (string, []byte) {
	t.Helper()
	return buildBody(t, []sipmime.Part{
		{ContentType: sipmime.TypeSDP, Content: []byte(testSDP)},
		{
			ContentType: sipmime.TypePIDF,
			CID:         "target123@atlanta.example.com",
			Disposition: "by-reference;handling=optional",
			Content:     []byte(testPIDF),
		},
	})
}

func TestBodyPartCounts(t *testing.T) {
	ct, body := ng911Body(t)

	tests := []struct {
		name     string
		rule     types.AssertRule
		wantPass bool
	}{
		{
			"total parts matches",
			types.AssertRule{Domain: types.AssertBody, Subject: "parts", Operator: types.AssertCount, Value: "2"},
			true,
		},
		{
			"total parts mismatch",
			types.AssertRule{Domain: types.AssertBody, Subject: "parts", Operator: types.AssertCount, Value: "3"},
			false,
		},
		{
			"single sdp part",
			types.AssertRule{Domain: types.AssertBody, Selector: sipmime.TypeSDP, Operator: types.AssertCount, Value: "1"},
			true,
		},
		{
			"pidf count",
			types.AssertRule{Domain: types.AssertBody, Selector: sipmime.TypePIDF, Operator: types.AssertCount, Value: "1"},
			true,
		},
		{
			"absent type counts zero",
			types.AssertRule{Domain: types.AssertBody, Selector: "application/isup", Operator: types.AssertCount, Value: "0"},
			true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := EvaluateBodyPart(tt.rule, ct, body)
			if r.Passed != tt.wantPass {
				t.Errorf("Passed = %v, want %v (error: %s)", r.Passed, tt.wantPass, r.Error)
			}
		})
	}
}

// The FreeSWITCH defect: a duplicate SDP part must fail a plain content
// assertion, not silently match the first part.
func TestDuplicateSDPPartIsAmbiguous(t *testing.T) {
	ct, body := buildBody(t, []sipmime.Part{
		{ContentType: sipmime.TypeSDP, Content: []byte(testSDP)},
		{ContentType: sipmime.TypeSDP, Content: []byte(testSDP)},
	})

	rule := types.AssertRule{
		Domain: types.AssertBody, Selector: sipmime.TypeSDP,
		Subject: "content", Operator: types.AssertContains, Value: "a=sendrecv",
	}
	r := EvaluateBodyPart(rule, ct, body)
	if r.Passed {
		t.Fatal("a content assertion passed against two matching parts; the duplicate went unnoticed")
	}
	if !strings.Contains(r.Error, "ambiguous") {
		t.Errorf("error = %q, want it to name the ambiguity", r.Error)
	}

	countRule := types.AssertRule{
		Domain: types.AssertBody, Selector: sipmime.TypeSDP,
		Operator: types.AssertCount, Value: "1",
	}
	if EvaluateBodyPart(countRule, ct, body).Passed {
		t.Error("count 1 passed against two SDP parts")
	}
}

func TestBodyPartContentAndHeaders(t *testing.T) {
	ct, body := ng911Body(t)

	tests := []struct {
		name     string
		rule     types.AssertRule
		wantPass bool
	}{
		{
			"content contains",
			types.AssertRule{Selector: sipmime.TypePIDF, Subject: "content", Operator: types.AssertContains, Value: "civicAddress"},
			true,
		},
		{
			"content missing",
			types.AssertRule{Selector: sipmime.TypePIDF, Subject: "content", Operator: types.AssertContains, Value: "geodetic"},
			false,
		},
		{
			"part present",
			types.AssertRule{Selector: sipmime.TypePIDF, Subject: "content", Operator: types.AssertPresent},
			true,
		},
		{
			"part absent when missing",
			types.AssertRule{Selector: "application/isup", Subject: "content", Operator: types.AssertAbsent},
			true,
		},
		{
			"part absent fails when present",
			types.AssertRule{Selector: sipmime.TypePIDF, Subject: "content", Operator: types.AssertAbsent},
			false,
		},
		{
			"content-id equals",
			types.AssertRule{Selector: sipmime.TypePIDF, Subject: "header:Content-ID", Operator: types.AssertEquals, Value: "target123@atlanta.example.com"},
			true,
		},
		{
			"content-id lowercase name still resolves",
			types.AssertRule{Selector: sipmime.TypePIDF, Subject: "header:content-id", Operator: types.AssertEquals, Value: "target123@atlanta.example.com"},
			true,
		},
		{
			"content-id wrong value",
			types.AssertRule{Selector: sipmime.TypePIDF, Subject: "header:Content-ID", Operator: types.AssertEquals, Value: "other@example.com"},
			false,
		},
		{
			"disposition contains",
			types.AssertRule{Selector: sipmime.TypePIDF, Subject: "header:Content-Disposition", Operator: types.AssertContains, Value: "by-reference"},
			true,
		},
		{
			"absent header",
			types.AssertRule{Selector: sipmime.TypeSDP, Subject: "header:Content-ID", Operator: types.AssertAbsent},
			true,
		},
		{
			"selector ignores content type parameters",
			types.AssertRule{Selector: "application/pidf+xml;charset=utf-8", Subject: "content", Operator: types.AssertPresent},
			true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.rule.Domain = types.AssertBody
			r := EvaluateBodyPart(tt.rule, ct, body)
			if r.Passed != tt.wantPass {
				t.Errorf("Passed = %v, want %v (error: %s)", r.Passed, tt.wantPass, r.Error)
			}
		})
	}
}

// A DUT that flattened the multipart must not silently satisfy a part
// assertion.
func TestBodyPartAgainstNonMultipart(t *testing.T) {
	rule := types.AssertRule{
		Domain: types.AssertBody, Selector: sipmime.TypeSDP,
		Subject: "content", Operator: types.AssertPresent,
	}
	r := EvaluateBodyPart(rule, "application/sdp", []byte(testSDP))
	if r.Passed {
		t.Fatal("part assertion passed against a flattened body")
	}
	if !strings.Contains(r.Error, "not multipart") {
		t.Errorf("error = %q, want it to say the body is not multipart", r.Error)
	}
}

func TestBodyPartMissingNamesWhatIsPresent(t *testing.T) {
	ct, body := ng911Body(t)
	rule := types.AssertRule{
		Domain: types.AssertBody, Selector: "application/EmergencyCallData.ProviderInfo+xml",
		Subject: "content", Operator: types.AssertContains, Value: "x",
	}
	r := EvaluateBodyPart(rule, ct, body)
	if r.Passed {
		t.Fatal("assertion passed against a part that is not there")
	}
	if !strings.Contains(r.Error, sipmime.TypeSDP) || !strings.Contains(r.Error, sipmime.TypePIDF) {
		t.Errorf("error = %q, want it to list the parts the body carries", r.Error)
	}
}

func TestEvaluateSDPInDescends(t *testing.T) {
	ct, body := ng911Body(t)

	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "codec", Operator: types.AssertContains, Value: "PCMU"}
	if r := EvaluateSDPIn(rule, ct, body); !r.Passed {
		t.Errorf("codec assertion failed against the SDP part: %s", r.Error)
	}

	dirRule := types.AssertRule{Domain: types.AssertSDP, Subject: "direction", Operator: types.AssertEquals, Value: "sendrecv"}
	if r := EvaluateSDPIn(dirRule, ct, body); !r.Passed {
		t.Errorf("direction assertion failed against the SDP part: %s", r.Error)
	}

	// Non-multipart still evaluates directly.
	if r := EvaluateSDPIn(rule, "application/sdp", []byte(testSDP)); !r.Passed {
		t.Errorf("plain SDP body regressed: %s", r.Error)
	}
}

func TestEvaluateSDPInRefusesAmbiguousAndMissing(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertSDP, Subject: "codec", Operator: types.AssertContains, Value: "PCMU"}

	twoCT, twoBody := buildBody(t, []sipmime.Part{
		{ContentType: sipmime.TypeSDP, Content: []byte(testSDP)},
		{ContentType: sipmime.TypeSDP, Content: []byte(testSDP)},
	})
	r := EvaluateSDPIn(rule, twoCT, twoBody)
	if r.Passed {
		t.Error("SDP assertion passed against two SDP parts")
	}
	if !strings.Contains(r.Error, "2 application/sdp parts") {
		t.Errorf("error = %q, want the part count named", r.Error)
	}

	noneCT, noneBody := buildBody(t, []sipmime.Part{
		{ContentType: sipmime.TypePIDF, Content: []byte(testPIDF)},
	})
	if r := EvaluateSDPIn(rule, noneCT, noneBody); r.Passed {
		t.Error("SDP assertion passed against a body with no SDP part")
	}
}

// A generated boundary makes an exact Content-Type match untestable.
func TestBodyTypeIgnoresBoundaryParameter(t *testing.T) {
	ct, _ := ng911Body(t)

	rule := types.AssertRule{Domain: types.AssertBody, Subject: "type", Operator: types.AssertEquals, Value: "multipart/mixed"}
	if r := EvaluateBody(rule, ct, ""); !r.Passed {
		t.Errorf("equals multipart/mixed failed against %q: %s", ct, r.Error)
	}

	wrong := types.AssertRule{Domain: types.AssertBody, Subject: "type", Operator: types.AssertEquals, Value: "multipart/alternative"}
	if r := EvaluateBody(wrong, ct, ""); r.Passed {
		t.Error("equals multipart/alternative passed against multipart/mixed")
	}
}

// EvaluateBody must route selector-bearing and "parts" rules to the
// multipart evaluator rather than the flat body subjects.
func TestEvaluateBodyRoutesPartRules(t *testing.T) {
	ct, body := ng911Body(t)

	partsRule := types.AssertRule{Domain: types.AssertBody, Subject: "parts", Operator: types.AssertCount, Value: "2"}
	if r := EvaluateBody(partsRule, ct, string(body)); !r.Passed {
		t.Errorf("parts count not routed: %s", r.Error)
	}

	selRule := types.AssertRule{
		Domain: types.AssertBody, Selector: sipmime.TypePIDF,
		Subject: "content", Operator: types.AssertContains, Value: "civicAddress",
	}
	if r := EvaluateBody(selRule, ct, string(body)); !r.Passed {
		t.Errorf("selector rule not routed: %s", r.Error)
	}
}

// Cardinality operators are defined at any match count; only
// single-part operators are ambiguous. count on a header subject asks a
// different question than it appears to, so it is rejected.
func TestCardinalityOperatorsAndHeaderCount(t *testing.T) {
	ct, body := buildBody(t, []sipmime.Part{
		{ContentType: sipmime.TypeSDP, Content: []byte(testSDP)},
		{ContentType: sipmime.TypeSDP, Content: []byte(testSDP)},
	})

	present := types.AssertRule{Domain: types.AssertBody, Selector: sipmime.TypeSDP, Subject: "content", Operator: types.AssertPresent}
	if r := EvaluateBodyPart(present, ct, body); !r.Passed {
		t.Errorf("present should hold for two matches: %s", r.Error)
	}

	absent := types.AssertRule{Domain: types.AssertBody, Selector: sipmime.TypeSDP, Subject: "content", Operator: types.AssertAbsent}
	if r := EvaluateBodyPart(absent, ct, body); r.Passed {
		t.Error("absent passed with two matching parts")
	}

	headerCount := types.AssertRule{
		Domain: types.AssertBody, Selector: sipmime.TypeSDP,
		Subject: "header:Content-ID", Operator: types.AssertCount, Value: "2",
	}
	r := EvaluateBodyPart(headerCount, ct, body)
	if r.Passed {
		t.Error("count on a header subject passed by counting parts instead")
	}
	if !strings.Contains(r.Error, "count applies to parts") {
		t.Errorf("error = %q, want it to reject count on a header", r.Error)
	}
}
