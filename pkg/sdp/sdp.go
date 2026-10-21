// Package sdp reads and rewrites session descriptions (RFC 8866) for the
// packages that handle SDP: splitting into sections, the audio section's
// formats, direction, a=crypto lines and the o= line.
//
// Readers accept CRLF or LF line endings and ignore blank lines and trailing
// spaces. They read the first audio section with a port, and an attribute
// applies to it when it sits in that section or at session level, the
// section's winning (RFC 8866 §5.13). Rewriters edit that section only and
// emit CRLF with blank lines dropped (RFC 8866 §5).
//
// diago refuses a description with more than one m= line and reads every a=
// line as session-wide, so the endpoint hands it the audio section only and
// answers the others itself (AudioOnly, Declined, Merge).
package sdp

import (
	"slices"
	"strings"
)

// Section is one m= section: its m= line without the prefix and the lines
// under it. Index is its position in the description, which an answer must
// keep (RFC 3264 §6).
type Section struct {
	Index int
	Line  string
	Attrs []string
}

// Media is the m= line's media type, such as "audio" or "video".
func (s Section) Media() string {
	return field(s.Line, 0)
}

// Port is the m= line's port without a port count (RFC 8866 §5.14); "0"
// means declined.
func (s Section) Port() string {
	port, _, _ := strings.Cut(field(s.Line, 1), "/")
	return port
}

// Proto is the m= line's transport profile, such as "RTP/AVP".
func (s Section) Proto() string {
	return field(s.Line, 2)
}

// PTs are the m= line's format tokens, as written.
func (s Section) PTs() []string {
	if f := strings.Fields(s.Line); len(f) > 3 {
		return f[3:]
	}
	return nil
}

// SetPTs replaces the m= line's format tokens. A line with no media, port
// and profile is left as it is.
func (s *Section) SetPTs(pts []string) {
	if f := strings.Fields(s.Line); len(f) >= 3 {
		s.Line = strings.Join(append(f[:3:3], pts...), " ")
	}
}

// Mid is the section's a=mid value, or "" without one.
func (s Section) Mid() string {
	for _, a := range s.Attrs {
		if v, ok := strings.CutPrefix(a, "a=mid:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// Has reports whether the section carries the exact attribute line attr.
func (s Section) Has(attr string) bool {
	return slices.Contains(s.Attrs, attr)
}

// Audio returns the first audio section with a port: a declined one (port 0,
// RFC 3264 §6) does not stand in for a live one after it.
func Audio(sections []Section) (Section, bool) {
	if i := audioIndex(sections); i >= 0 {
		return sections[i], true
	}
	return Section{}, false
}

func audioIndex(sections []Section) int {
	return slices.IndexFunc(sections, func(s Section) bool { return s.Media() == "audio" && s.Port() != "0" })
}

// Split returns the session-level lines and the media sections. Line
// endings, blank lines and trailing spaces are dropped.
func Split(body []byte) (session []string, sections []Section) {
	for line := range strings.Lines(string(body)) {
		line = strings.TrimRight(line, " \t\r\n")
		switch {
		case line == "":
		case strings.HasPrefix(line, "m="):
			sections = append(sections, Section{Index: len(sections), Line: line[2:]})
		case len(sections) == 0:
			session = append(session, line)
		default:
			s := &sections[len(sections)-1]
			s.Attrs = append(s.Attrs, line)
		}
	}
	return session, sections
}

// Join renders session lines and sections as a description.
func Join(session []string, sections []Section) []byte {
	var b strings.Builder
	for _, l := range session {
		b.WriteString(l + "\r\n")
	}
	for _, s := range sections {
		b.WriteString("m=" + s.Line + "\r\n")
		for _, a := range s.Attrs {
			b.WriteString(a + "\r\n")
		}
	}
	return []byte(b.String())
}

// Scope is the lines in force for the audio section: the session's, then
// the section's own, so a scan that keeps the last match gives the section
// precedence (RFC 8866 §5.13).
func Scope(body []byte) []string {
	session, sections := Split(body)
	audio, _ := Audio(sections)
	return slices.Concat(session, audio.Attrs)
}

// Has reports whether the audio section or the session carries the exact
// attribute line attr, such as "a=rtcp-mux".
func Has(body []byte, attr string) bool {
	return slices.Contains(Scope(body), attr)
}

// EditAudio rewrites body's audio section through edit. A body without one
// is returned as it is.
func EditAudio(body []byte, edit func(*Section)) []byte {
	session, sections := Split(body)
	i := audioIndex(sections)
	if i < 0 {
		return body
	}
	edit(&sections[i])
	return Join(session, sections)
}

// AudioOnly reduces body to its session part and audio section, and
// returns that section's mid and the sections it removed, in order. Without
// a live audio section the first audio section is kept, declined as it is,
// so an answer still has one m= line per offered one.
func AudioOnly(body []byte) (audio []byte, mid string, removed []Section) {
	session, sections := Split(body)
	i := audioIndex(sections)
	if i < 0 {
		i = slices.IndexFunc(sections, func(s Section) bool { return s.Media() == "audio" })
	}
	var kept []Section
	for j, s := range sections {
		if j == i {
			kept = append(kept, s)
			mid = s.Mid()
			continue
		}
		removed = append(removed, s)
	}
	if len(removed) == 0 {
		return body, mid, nil
	}
	return Join(session, kept), mid, removed
}

// Declined answers offered sections with port 0 (RFC 3264 §6), keeping the
// mid so a BUNDLE answer still pairs with the offer (RFC 8843 §7.3).
func Declined(offered []Section) []Section {
	out := make([]Section, 0, len(offered))
	for _, s := range offered {
		fields := strings.Fields(s.Line)
		if len(fields) > 1 {
			fields[1] = "0"
		}
		d := Section{Index: s.Index, Line: strings.Join(fields, " ")}
		if mid := s.Mid(); mid != "" {
			d.Attrs = []string{"a=mid:" + mid}
		}
		out = append(out, d)
	}
	return out
}

// DeclinedAudio is body's first audio section when no audio section has a
// port: the one AudioOnly keeps, which an answer must decline too.
func DeclinedAudio(body []byte) (Section, bool) {
	_, sections := Split(body)
	if audioIndex(sections) >= 0 {
		return Section{}, false
	}
	i := slices.IndexFunc(sections, func(s Section) bool { return s.Media() == "audio" })
	if i < 0 {
		return Section{}, false
	}
	return sections[i], true
}

// DeclineAudio replaces body's audio section with offered declined (RFC 3264
// §6: a stream offered with port zero is answered with port zero), keeping
// body's session part and other sections.
func DeclineAudio(body []byte, offered Section) []byte {
	session, sections := Split(body)
	i := audioIndex(sections)
	if i < 0 {
		return body
	}
	d := Declined([]Section{offered})[0]
	d.Index = sections[i].Index
	sections[i] = d
	return Join(session, sections)
}

// Merge puts extra sections, in ascending Index order, back into body at
// their index; body's own sections fill the remaining slots in order.
func Merge(body []byte, extra []Section) []byte {
	if len(extra) == 0 {
		return body
	}
	session, own := Split(body)
	merged := make([]Section, 0, len(own)+len(extra))
	for len(own) > 0 || len(extra) > 0 {
		if len(extra) > 0 && (len(own) == 0 || extra[0].Index <= len(merged)) {
			merged, extra = append(merged, extra[0]), extra[1:]
		} else {
			merged, own = append(merged, own[0]), own[1:]
		}
	}
	return Join(session, merged)
}

func field(line string, i int) string {
	if f := strings.Fields(line); i < len(f) {
		return f[i]
	}
	return ""
}
