package sdp

import (
	"slices"
	"strconv"
	"strings"
)

// Format is one payload type of an m= line with its a=rtpmap and a=fmtp
// (RFC 8866 §6.6, §6.15). A static type without an a=rtpmap carries its
// RFC 3551 assignment; a dynamic one without a valid a=rtpmap has no Name.
type Format struct {
	PT       uint8
	Name     string // encoding name as written
	Clock    int    // 0 when unknown
	Channels int    // 0 when not given
	Fmtp     string // a=fmtp parameters, "" for none
}

// Is reports whether the format's encoding name is name, in any case.
func (f Format) Is(name string) bool {
	return strings.EqualFold(f.Name, name)
}

// Rtpmap renders the format's a=rtpmap line.
func (f Format) Rtpmap() string {
	s := "a=rtpmap:" + strconv.Itoa(int(f.PT)) + " " + f.Name + "/" + strconv.Itoa(f.Clock)
	if f.Channels > 0 {
		s += "/" + strconv.Itoa(f.Channels)
	}
	return s
}

// static are the RFC 3551 §6 payload type assignments. G.722's RTP clock is
// 8000 (§4.5.2).
var static = map[uint8]Format{
	0: {Name: "PCMU", Clock: 8000}, 3: {Name: "GSM", Clock: 8000}, 4: {Name: "G723", Clock: 8000},
	5: {Name: "DVI4", Clock: 8000}, 6: {Name: "DVI4", Clock: 16000}, 7: {Name: "LPC", Clock: 8000},
	8: {Name: "PCMA", Clock: 8000}, 9: {Name: "G722", Clock: 8000}, 10: {Name: "L16", Clock: 44100, Channels: 2},
	11: {Name: "L16", Clock: 44100}, 12: {Name: "QCELP", Clock: 8000}, 13: {Name: "CN", Clock: 8000},
	14: {Name: "MPA", Clock: 90000}, 15: {Name: "G728", Clock: 8000}, 16: {Name: "DVI4", Clock: 11025},
	17: {Name: "DVI4", Clock: 22050}, 18: {Name: "G729", Clock: 8000},
	25: {Name: "CelB", Clock: 90000}, 26: {Name: "JPEG", Clock: 90000}, 28: {Name: "nv", Clock: 90000},
	31: {Name: "H261", Clock: 90000}, 32: {Name: "MPV", Clock: 90000}, 33: {Name: "MP2T", Clock: 90000},
	34: {Name: "H263", Clock: 90000},
}

// Static is the RFC 3551 assignment of payload type pt, false for a dynamic
// or unassigned one.
func Static(pt uint8) (Format, bool) {
	f, ok := static[pt]
	f.PT = pt
	return f, ok
}

// Formats are the audio section's payload types, in m= order; nil without a
// live audio section.
func Formats(body []byte) []Format {
	_, sections := Split(body)
	audio, ok := Audio(sections)
	if !ok {
		return nil
	}
	return audio.Formats()
}

// Formats parses the section's payload types, in m= order. A payload type
// counts only when the m= line lists it; an a=rtpmap without an encoding
// name or a positive clock is ignored.
func (s Section) Formats() []Format {
	var out []Format
	for _, tok := range s.PTs() {
		pt, err := strconv.ParseUint(tok, 10, 7)
		if err != nil {
			continue
		}
		f, _ := Static(uint8(pt))
		out = append(out, f)
	}
	at := func(tok string) int {
		pt, err := strconv.ParseUint(tok, 10, 7)
		if err != nil {
			return -1
		}
		return slices.IndexFunc(out, func(f Format) bool { return f.PT == uint8(pt) })
	}
	for _, a := range s.Attrs {
		if v, ok := strings.CutPrefix(a, "a=rtpmap:"); ok {
			f := strings.Fields(v)
			if len(f) < 2 {
				continue
			}
			name, rest, _ := strings.Cut(f[1], "/")
			clock, channels, _ := strings.Cut(rest, "/")
			c, err := strconv.Atoi(clock)
			i := at(f[0])
			if i < 0 || name == "" || err != nil || c <= 0 {
				continue
			}
			ch, _ := strconv.Atoi(channels)
			out[i].Name, out[i].Clock, out[i].Channels = name, c, ch
		} else if v, ok := strings.CutPrefix(a, "a=fmtp:"); ok {
			tok, params, _ := strings.Cut(v, " ")
			if i := at(tok); i >= 0 && out[i].Fmtp == "" {
				out[i].Fmtp = strings.TrimSpace(params)
			}
		}
	}
	return out
}

// Keep drops the payload types keep rejects from the m= line, with their
// a=rtpmap, a=fmtp and a=rtcp-fb lines.
func (s *Section) Keep(keep func(Format) bool) {
	kept := []string{}
	drop := map[string]bool{}
	for _, f := range s.Formats() {
		tok := strconv.Itoa(int(f.PT))
		if keep(f) {
			kept = append(kept, tok)
		} else {
			drop[tok] = true
		}
	}
	s.SetPTs(kept)
	s.Attrs = slices.DeleteFunc(s.Attrs, func(a string) bool {
		pt, ok := formatAttr(a)
		return ok && drop[pt]
	})
}

// formatAttr is the payload type token an a=rtpmap, a=fmtp or a=rtcp-fb
// line is about; false for other lines and for the a=rtcp-fb:* wildcard.
func formatAttr(a string) (string, bool) {
	for _, p := range []string{"a=rtpmap:", "a=fmtp:", "a=rtcp-fb:"} {
		if rest, ok := strings.CutPrefix(a, p); ok {
			pt, _, _ := strings.Cut(rest, " ")
			return pt, pt != "*"
		}
	}
	return "", false
}

// SetFormat makes f's a=rtpmap and a=fmtp the lines of its payload type, in
// place of its a=rtpmap (at the end without one); its a=rtcp-fb lines stay.
func (s *Section) SetFormat(f Format) {
	tok := strconv.Itoa(int(f.PT))
	lines := []string{f.Rtpmap()}
	if f.Fmtp != "" {
		lines = append(lines, "a=fmtp:"+tok+" "+f.Fmtp)
	}
	at := slices.IndexFunc(s.Attrs, func(a string) bool { return strings.HasPrefix(a, "a=rtpmap:"+tok+" ") })
	out := make([]string, 0, len(s.Attrs)+1)
	for i, a := range s.Attrs {
		if i == at {
			out = append(out, lines...)
		}
		if pt, ok := formatAttr(a); ok && pt == tok && !strings.HasPrefix(a, "a=rtcp-fb:") {
			continue
		}
		out = append(out, a)
	}
	if at < 0 {
		out = append(out, lines...)
	}
	s.Attrs = out
}
