package sdp

import (
	"slices"
	"strings"
)

// directions are the direction attributes (RFC 8866 §6.7).
var directions = []string{"sendrecv", "sendonly", "recvonly", "inactive"}

// Direction is the audio section's direction: its last direction attribute,
// else the session's, else sendrecv (RFC 8866 §6.7).
func Direction(body []byte) string {
	dir := "sendrecv"
	for _, l := range Scope(body) {
		if d, ok := directionAttr(l); ok {
			dir = d
		}
	}
	return dir
}

// SetDirection makes dir the section's one direction attribute, last.
func (s *Section) SetDirection(dir string) {
	s.Attrs = slices.DeleteFunc(s.Attrs, func(a string) bool {
		_, ok := directionAttr(a)
		return ok
	})
	s.Attrs = append(s.Attrs, "a="+dir)
}

func directionAttr(line string) (string, bool) {
	d, ok := strings.CutPrefix(line, "a=")
	return d, ok && slices.Contains(directions, d)
}
