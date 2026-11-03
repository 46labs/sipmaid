package sdp

import (
	"slices"
	"strconv"
	"strings"
)

// SetPtime makes a=ptime:ms the section's packetization attribute (RFC 8866
// §6.4) and drops a=maxptime, which a peer would otherwise clamp the new
// value to.
func (s *Section) SetPtime(ms int) {
	s.Attrs = slices.DeleteFunc(s.Attrs, func(a string) bool {
		return strings.HasPrefix(a, "a=ptime:") || strings.HasPrefix(a, "a=maxptime:")
	})
	s.Attrs = append(s.Attrs, "a=ptime:"+strconv.Itoa(ms))
}
