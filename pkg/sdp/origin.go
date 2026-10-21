package sdp

import (
	"strconv"
	"strings"
)

// Origin is the o= line (RFC 8866 §5.2).
type Origin struct {
	Username          string
	ID, Version       uint64
	NetType, AddrType string
	Address           string
}

// String renders the o= line.
func (o Origin) String() string {
	return "o=" + strings.Join([]string{o.Username, strconv.FormatUint(o.ID, 10), strconv.FormatUint(o.Version, 10), o.NetType, o.AddrType, o.Address}, " ")
}

// ParseOrigin reads body's session-level o= line; false without one of six
// fields whose session id and version are decimal numbers in range.
func ParseOrigin(body []byte) (Origin, bool) {
	session, _ := Split(body)
	_, o, ok := originLine(session)
	return o, ok
}

// EditOrigin rewrites body's o= line through edit; a body ParseOrigin
// refuses is returned as it is.
func EditOrigin(body []byte, edit func(*Origin)) []byte {
	session, sections := Split(body)
	i, o, ok := originLine(session)
	if !ok {
		return body
	}
	edit(&o)
	session[i] = o.String()
	return Join(session, sections)
}

// originLine parses the first o= line of session, returning its index.
func originLine(session []string) (int, Origin, bool) {
	for i, l := range session {
		rest, ok := strings.CutPrefix(l, "o=")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) != 6 {
			return i, Origin{}, false
		}
		id, err1 := strconv.ParseUint(f[1], 10, 64)
		ver, err2 := strconv.ParseUint(f[2], 10, 64)
		if err1 != nil || err2 != nil {
			return i, Origin{}, false
		}
		return i, Origin{Username: f[0], ID: id, Version: ver, NetType: f[3], AddrType: f[4], Address: f[5]}, true
	}
	return -1, Origin{}, false
}
