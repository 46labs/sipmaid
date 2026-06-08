package media

import "bytes"

// rtcpMuxAttr is the exact SDP attribute line for RTCP multiplexing per
// RFC 5761 §5.1.3. The receiver MUST line-anchor the match so a
// substring like `a=rtcp-muxnope` or `a=fmtp:0 rtcp-mux` does NOT
// trigger a false positive.
var rtcpMuxAttr = []byte("a=rtcp-mux")

// HasSDPRTCPMux returns true if body contains an SDP `a=rtcp-mux`
// attribute on its own line. Matching is anchored: the line must start
// with the attribute and end at CR or LF (or end-of-body). Empty or
// nil bodies return false.
//
// Used by the cluster-5 #7 (scoped) `rtcp_mux_negotiated` check to
// determine whether each side of an SDP offer/answer pair indicated
// support for RTCP multiplexing.
func HasSDPRTCPMux(body []byte) bool {
	for len(body) > 0 {
		// Find the next candidate line that starts with the attr.
		idx := bytes.Index(body, rtcpMuxAttr)
		if idx < 0 {
			return false
		}
		// Anchor at start of line: index 0 or preceded by \n.
		startOK := idx == 0 || body[idx-1] == '\n'
		// Anchor at end: end of body or followed by \r or \n.
		end := idx + len(rtcpMuxAttr)
		endOK := end == len(body) || body[end] == '\r' || body[end] == '\n'
		if startOK && endOK {
			return true
		}
		// Skip past this candidate and keep looking.
		body = body[end:]
	}
	return false
}
