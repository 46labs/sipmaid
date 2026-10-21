// Package sipmime assembles and parses multipart SIP message bodies
// (RFC 5621), such as an NG911 INVITE carrying SDP alongside a PIDF-LO
// location object.
//
// Named sipmime so it does not shadow the stdlib mime it uses.
package sipmime

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/textproto"
	"strings"
)

// Well-known part content types.
const (
	TypeSDP  = "application/sdp"
	TypePIDF = "application/pidf+xml"
)

// Part is one MIME body part. Headers carries anything beyond the three
// named fields, keyed in canonical MIME form.
type Part struct {
	ContentType string
	CID         string
	Disposition string
	Content     []byte
	Headers     map[string]string
}

// Header returns a part header by name, case-insensitively.
func (p Part) Header(name string) (string, bool) {
	switch textproto.CanonicalMIMEHeaderKey(name) {
	case "Content-Type":
		return p.ContentType, p.ContentType != ""
	case "Content-Id":
		return p.CID, p.CID != ""
	case "Content-Disposition":
		return p.Disposition, p.Disposition != ""
	}
	v, ok := p.Headers[textproto.CanonicalMIMEHeaderKey(name)]
	return v, ok
}

// BaseType strips parameters from a content type and lowercases it.
// Values that will not parse are still reduced, so a malformed content
// type from a DUT stays selectable.
func BaseType(contentType string) string {
	if contentType == "" {
		return ""
	}
	if mt, _, err := mime.ParseMediaType(contentType); err == nil {
		return strings.ToLower(mt)
	}
	base, _, _ := strings.Cut(contentType, ";")
	return strings.ToLower(strings.TrimSpace(base))
}

// IsMultipart reports whether a content type denotes a multipart body.
func IsMultipart(contentType string) bool {
	return strings.HasPrefix(BaseType(contentType), "multipart/")
}

// Boundary extracts the boundary parameter from a multipart content type.
func Boundary(contentType string) string {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	return params["boundary"]
}

// Assemble builds a multipart/mixed body from parts and returns it with
// the Content-Type header value naming the generated boundary.
func Assemble(parts []Part) (body []byte, contentType string, err error) {
	if len(parts) == 0 {
		return nil, "", errors.New("assemble: no parts")
	}

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)

	for i, p := range parts {
		h := make(textproto.MIMEHeader, 3+len(p.Headers))
		if p.ContentType != "" {
			h.Set("Content-Type", p.ContentType)
		}
		if p.CID != "" {
			// Direct assignment, not Set: textproto would canonicalize
			// to "Content-Id" and RFC 5621 spells it "Content-ID".
			h["Content-ID"] = []string{bracket(p.CID)}
		}
		if p.Disposition != "" {
			h.Set("Content-Disposition", p.Disposition)
		}
		for k, v := range p.Headers {
			h.Set(k, v)
		}
		pw, cerr := w.CreatePart(h)
		if cerr != nil {
			return nil, "", fmt.Errorf("assemble part %d: %w", i, cerr)
		}
		if _, werr := pw.Write(p.Content); werr != nil {
			return nil, "", fmt.Errorf("assemble part %d: %w", i, werr)
		}
	}

	if cerr := w.Close(); cerr != nil {
		return nil, "", fmt.Errorf("assemble: close: %w", cerr)
	}

	ct := mime.FormatMediaType("multipart/mixed", map[string]string{"boundary": w.Boundary()})
	return buf.Bytes(), ct, nil
}

// Parse splits a multipart body into parts. A malformed body returns
// the parts read so far ALONGSIDE a non-nil error, so callers can still
// assert on a truncated DUT body. Check the parts, not just the error.
func Parse(contentType string, body []byte) ([]Part, error) {
	if !IsMultipart(contentType) {
		return nil, fmt.Errorf("parse: content type %q is not multipart", contentType)
	}
	boundary := Boundary(contentType)
	if boundary == "" {
		return nil, fmt.Errorf("parse: multipart content type %q has no boundary parameter", contentType)
	}

	var parts []Part
	mr := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		mp, err := mr.NextPart()
		if err == io.EOF {
			return parts, nil
		}
		if err != nil {
			return parts, fmt.Errorf("parse: after %d part(s): %w", len(parts), err)
		}

		content, rerr := io.ReadAll(mp)
		p := Part{
			ContentType: mp.Header.Get("Content-Type"),
			CID:         unbracket(mp.Header.Get("Content-ID")),
			Disposition: mp.Header.Get("Content-Disposition"),
			Content:     content,
		}
		for k, vs := range mp.Header {
			switch k {
			case "Content-Type", "Content-Id", "Content-Disposition":
				continue
			}
			if len(vs) > 0 {
				if p.Headers == nil {
					p.Headers = make(map[string]string, 2)
				}
				p.Headers[k] = vs[0]
			}
		}
		parts = append(parts, p)

		if rerr != nil {
			return parts, fmt.Errorf("parse: reading part %d: %w", len(parts)-1, rerr)
		}
	}
}

// Select returns the parts whose base content type matches, ignoring
// parameters and case.
func Select(parts []Part, contentType string) []Part {
	want := BaseType(contentType)
	var out []Part
	for _, p := range parts {
		if BaseType(p.ContentType) == want {
			out = append(out, p)
		}
	}
	return out
}

// SDPFromBody returns the SDP a body carries, or nil when it carries
// none. A multipart body with zero or with two-plus SDP parts yields
// nil: "which SDP" has no correct answer, and a duplicate SDP part is a
// DUT defect this must not paper over. An empty content type stays
// permissive, since callers historically read any body as SDP.
func SDPFromBody(contentType string, body []byte) []byte {
	if len(body) == 0 {
		return nil
	}
	if IsMultipart(contentType) {
		parts, _ := Parse(contentType, body)
		sdp := Select(parts, TypeSDP)
		if len(sdp) != 1 {
			return nil
		}
		return sdp[0].Content
	}
	switch BaseType(contentType) {
	case "", TypeSDP:
		return body
	}
	return nil
}

// bracket wraps a Content-ID for the wire. Scenarios author it bare
// because RFC 2392 cid: URLs reference the bracketless form.
func bracket(cid string) string {
	if strings.HasPrefix(cid, "<") && strings.HasSuffix(cid, ">") {
		return cid
	}
	return "<" + cid + ">"
}

// unbracket strips the angle brackets from a wire Content-ID.
func unbracket(cid string) string {
	cid = strings.TrimSpace(cid)
	if strings.HasPrefix(cid, "<") && strings.HasSuffix(cid, ">") && len(cid) >= 2 {
		return cid[1 : len(cid)-1]
	}
	return cid
}
