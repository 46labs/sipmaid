// Package sdp splits a session description into its media sections. diago
// refuses a description with more than one m= line and reads every a= line
// as session-wide, so the endpoint hands it the audio section only and
// answers the others itself.
package sdp

import "strings"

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

// Port is the m= line's port; "0" means declined.
func (s Section) Port() string {
	return field(s.Line, 1)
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

// Audio returns the first audio section.
func Audio(sections []Section) (Section, bool) {
	for _, s := range sections {
		if s.Media() == "audio" {
			return s, true
		}
	}
	return Section{}, false
}

// Split returns the session-level lines and the media sections.
func Split(body []byte) (session []string, sections []Section) {
	for line := range strings.Lines(string(body)) {
		line = strings.TrimRight(line, "\r\n")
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

// AudioOnly reduces body to its session part and first audio section, and
// returns that section's mid and the sections it removed, in order.
func AudioOnly(body []byte) (audio []byte, mid string, removed []Section) {
	session, sections := Split(body)
	var kept []Section
	for _, s := range sections {
		if len(kept) == 0 && s.Media() == "audio" {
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
