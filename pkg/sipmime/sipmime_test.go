package sipmime

import (
	"bytes"
	"strings"
	"testing"
)

const sampleSDP = "v=0\r\no=- 1 1 IN IP4 10.0.0.1\r\ns=-\r\nc=IN IP4 10.0.0.1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 0\r\na=sendrecv\r\n"

const samplePIDF = `<?xml version="1.0" encoding="UTF-8"?>
<presence xmlns="urn:ietf:params:xml:ns:pidf">
  <civicAddress xmlns="urn:ietf:params:xml:ns:pidf:geopriv10:civicAddr">
    <country>US</country>
  </civicAddress>
</presence>`

func TestBaseType(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"bare", "application/sdp", "application/sdp"},
		{"with charset", "application/pidf+xml;charset=utf-8", "application/pidf+xml"},
		{"with space before param", "application/pidf+xml; charset=utf-8", "application/pidf+xml"},
		{"uppercase", "Application/PIDF+XML", "application/pidf+xml"},
		{"multipart with boundary", "multipart/mixed;boundary=abc123", "multipart/mixed"},
		{"malformed params still reduces", "application/sdp;;;", "application/sdp"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := BaseType(tt.in); got != tt.want {
				t.Errorf("BaseType(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestIsMultipart(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"multipart/mixed;boundary=x", true},
		{"multipart/alternative", true},
		{"application/sdp", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := IsMultipart(tt.in); got != tt.want {
				t.Errorf("IsMultipart(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestAssembleParseRoundTrip(t *testing.T) {
	in := []Part{
		{ContentType: TypeSDP, Content: []byte(sampleSDP)},
		{
			ContentType: TypePIDF,
			CID:         "target123@atlanta.example.com",
			Disposition: "by-reference;handling=optional",
			Content:     []byte(samplePIDF),
		},
	}

	body, ct, err := Assemble(in)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	if !IsMultipart(ct) {
		t.Fatalf("Assemble content type %q is not multipart", ct)
	}
	if Boundary(ct) == "" {
		t.Fatalf("Assemble content type %q carries no boundary", ct)
	}

	out, err := Parse(ct, body)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("got %d parts, want 2", len(out))
	}

	if BaseType(out[0].ContentType) != TypeSDP {
		t.Errorf("part 0 type = %q, want %q", out[0].ContentType, TypeSDP)
	}
	if !bytes.Equal(out[0].Content, []byte(sampleSDP)) {
		t.Errorf("part 0 content round-trip mismatch")
	}
	if BaseType(out[1].ContentType) != TypePIDF {
		t.Errorf("part 1 type = %q, want %q", out[1].ContentType, TypePIDF)
	}
	if out[1].CID != "target123@atlanta.example.com" {
		t.Errorf("part 1 CID = %q, want unbracketed target123@atlanta.example.com", out[1].CID)
	}
	if out[1].Disposition != "by-reference;handling=optional" {
		t.Errorf("part 1 disposition = %q", out[1].Disposition)
	}
	if !bytes.Equal(out[1].Content, []byte(samplePIDF)) {
		t.Errorf("part 1 content round-trip mismatch")
	}
}

// Content-ID goes on the wire bracketed per RFC 2392 even though the
// scenario authors it bare, and comes back bare.
func TestAssembleBracketsContentID(t *testing.T) {
	body, _, err := Assemble([]Part{{ContentType: TypePIDF, CID: "abc@example.com", Content: []byte("x")}})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	if !strings.Contains(string(body), "Content-ID: <abc@example.com>") {
		t.Errorf("wire body missing bracketed Content-ID:\n%s", body)
	}
}

func TestAssembleAlreadyBracketedCIDNotDoubled(t *testing.T) {
	body, _, err := Assemble([]Part{{ContentType: TypePIDF, CID: "<abc@example.com>", Content: []byte("x")}})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	if strings.Contains(string(body), "<<") {
		t.Errorf("Content-ID double-bracketed:\n%s", body)
	}
}

func TestAssembleNoParts(t *testing.T) {
	if _, _, err := Assemble(nil); err == nil {
		t.Fatal("Assemble(nil) succeeded, want error")
	}
}

// A body truncated before its closing delimiter must still yield the
// parts that were readable. Losing them would defeat the point of
// asserting on a malformed DUT body.
func TestParseTruncatedRetainsParts(t *testing.T) {
	body, ct, err := Assemble([]Part{
		{ContentType: TypeSDP, Content: []byte(sampleSDP)},
		{ContentType: TypePIDF, Content: []byte(samplePIDF)},
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}

	closing := "\r\n--" + Boundary(ct) + "--"
	idx := bytes.LastIndex(body, []byte(closing))
	if idx < 0 {
		t.Fatalf("closing delimiter not found in assembled body")
	}
	truncated := body[:idx]

	parts, err := Parse(ct, truncated)
	if err == nil {
		t.Error("Parse of truncated body returned nil error, want a framing error")
	}
	if len(parts) == 0 {
		t.Fatal("Parse of truncated body discarded all parts; partial results must be retained")
	}
	if BaseType(parts[0].ContentType) != TypeSDP {
		t.Errorf("retained part 0 type = %q, want %q", parts[0].ContentType, TypeSDP)
	}
	if !bytes.Equal(parts[0].Content, []byte(sampleSDP)) {
		t.Errorf("retained part 0 content mismatch")
	}
}

func TestParseNonMultipart(t *testing.T) {
	if _, err := Parse("application/sdp", []byte(sampleSDP)); err == nil {
		t.Fatal("Parse of non-multipart returned nil error")
	}
}

func TestParseMissingBoundary(t *testing.T) {
	if _, err := Parse("multipart/mixed", []byte("whatever")); err == nil {
		t.Fatal("Parse without boundary parameter returned nil error")
	}
}

func TestSelect(t *testing.T) {
	parts := []Part{
		{ContentType: "application/sdp"},
		{ContentType: "Application/PIDF+XML;charset=utf-8"},
		{ContentType: "application/sdp"},
	}
	if got := len(Select(parts, TypeSDP)); got != 2 {
		t.Errorf("Select(sdp) = %d parts, want 2", got)
	}
	if got := len(Select(parts, TypePIDF)); got != 1 {
		t.Errorf("Select(pidf) matched %d parts, want 1 (case and param insensitive)", got)
	}
	if got := len(Select(parts, "text/plain")); got != 0 {
		t.Errorf("Select(text/plain) = %d parts, want 0", got)
	}
}

func TestSDPFromBody(t *testing.T) {
	twoSDP, twoSDPCT, err := Assemble([]Part{
		{ContentType: TypeSDP, Content: []byte(sampleSDP)},
		{ContentType: TypeSDP, Content: []byte(sampleSDP)},
	})
	if err != nil {
		t.Fatalf("Assemble two-SDP: %v", err)
	}
	oneSDP, oneSDPCT, err := Assemble([]Part{
		{ContentType: TypeSDP, Content: []byte(sampleSDP)},
		{ContentType: TypePIDF, Content: []byte(samplePIDF)},
	})
	if err != nil {
		t.Fatalf("Assemble one-SDP: %v", err)
	}
	noSDP, noSDPCT, err := Assemble([]Part{
		{ContentType: TypePIDF, Content: []byte(samplePIDF)},
	})
	if err != nil {
		t.Fatalf("Assemble no-SDP: %v", err)
	}

	tests := []struct {
		name        string
		contentType string
		body        []byte
		want        []byte
	}{
		{"plain sdp", "application/sdp", []byte(sampleSDP), []byte(sampleSDP)},
		{"absent content type stays permissive", "", []byte(sampleSDP), []byte(sampleSDP)},
		{"multipart single sdp part", oneSDPCT, oneSDP, []byte(sampleSDP)},
		{"multipart duplicate sdp is not resolvable", twoSDPCT, twoSDP, nil},
		{"multipart without sdp", noSDPCT, noSDP, nil},
		{"pidf singlepart must not masquerade as sdp", TypePIDF, []byte(samplePIDF), nil},
		{"empty body", "application/sdp", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SDPFromBody(tt.contentType, tt.body)
			if !bytes.Equal(got, tt.want) {
				t.Errorf("SDPFromBody() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPartHeader(t *testing.T) {
	p := Part{
		ContentType: TypePIDF,
		CID:         "abc@example.com",
		Disposition: "by-reference;handling=optional",
		Headers:     map[string]string{"Content-Length": "42"},
	}
	tests := []struct {
		name   string
		want   string
		wantOK bool
	}{
		{"Content-Type", TypePIDF, true},
		{"content-type", TypePIDF, true},
		{"Content-ID", "abc@example.com", true},
		{"content-id", "abc@example.com", true},
		{"Content-Disposition", "by-reference;handling=optional", true},
		{"Content-Length", "42", true},
		{"X-Absent", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := p.Header(tt.name)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("Header(%q) = (%q, %v), want (%q, %v)", tt.name, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}
