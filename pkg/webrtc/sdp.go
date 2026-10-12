package webrtc

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Local is what this endpoint adds to diago's SDP so a WebRTC peer can
// connect: ICE credentials and host candidates (RFC 8839), one bundled
// media section (RFC 9143) with RTCP multiplexed (RFC 5761).
type Local struct {
	Ufrag      string
	Pwd        string
	Candidates []string // "candidate:..." attribute values without the "a=" prefix
	// Video adds a bundled recvonly VP8 section on the audio port, as a
	// browser without a camera offers it. Offers only.
	Video bool
	// Mid is the audio section's identification tag (RFC 5888); an answer
	// repeats the offered one. Empty means "0".
	Mid string
}

// VideoPayloadType is the VP8 payload type of the video offer, outside
// 64..95 like the audio types (RFC 5761 §4).
const VideoPayloadType = 97

// Remote is what the peer's SDP must carry before any ICE or DTLS work
// starts. Everything is required: a WebRTC peer that omits one of these is
// a defect the scenario should see, not a session that hangs.
type Remote struct {
	Ufrag       string
	Pwd         string
	Candidates  []string
	Fingerprint string // SHA-256 value
	Setup       string // actpass, active, passive
	RTCPMux     bool
}

// Decorate rewrites a diago DTLS-SRTP offer or answer into a WebRTC one:
// the UDP/TLS/RTP/SAVPF profile, a=rtcp-mux, a=mid:0 under a=group:BUNDLE,
// the ICE attributes, and with l.Video a bundled recvonly video section
// repeating the transport attributes. Dynamic payload types in 64..95 are refused:
// with RTCP on the RTP port they are indistinguishable from RTCP (RFC 5761
// §4), and the demux relies on that rule being exact.
func Decorate(sdp []byte, l Local) ([]byte, error) {
	if l.Ufrag == "" || l.Pwd == "" || len(l.Candidates) == 0 {
		return nil, errors.New("webrtc: local ICE credentials or candidates missing")
	}
	lines := splitLines(sdp)
	out := make([]string, 0, len(lines)+6+len(l.Candidates))
	mid := l.Mid
	if mid == "" {
		mid = "0"
	}
	bundle := "a=group:BUNDLE " + mid
	if l.Video {
		bundle += " 1"
	}
	var port string
	var dtls []string // a=setup and a=fingerprint, repeated in the video section
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "m=audio "):
			if port != "" {
				return nil, errors.New("webrtc: more than one audio media section")
			}
			fields := strings.Fields(line)
			if len(fields) < 4 {
				return nil, fmt.Errorf("webrtc: malformed media line %q", line)
			}
			switch fields[2] {
			case "UDP/TLS/RTP/SAVP", "UDP/TLS/RTP/SAVPF":
			default:
				return nil, fmt.Errorf("webrtc: media profile %q is not DTLS-SRTP", fields[2])
			}
			fields[2] = "UDP/TLS/RTP/SAVPF"
			for _, f := range fields[3:] {
				pt, err := strconv.Atoi(f)
				if err != nil {
					return nil, fmt.Errorf("webrtc: payload type %q: %w", f, err)
				}
				if pt >= 64 && pt <= 95 {
					return nil, fmt.Errorf("webrtc: payload type %d collides with RTCP under rtcp-mux (RFC 5761 §4)", pt)
				}
			}
			port = fields[1]
			out = append(out, strings.Join(fields, " "))
		case strings.HasPrefix(line, "m="):
			return nil, fmt.Errorf("webrtc: unsupported media section %q", line)
		case strings.HasPrefix(line, "t="):
			out = append(out, line, bundle)
		case strings.HasPrefix(line, "a=setup:"), strings.HasPrefix(line, "a=fingerprint:"):
			dtls = append(dtls, line)
			out = append(out, line)
		default:
			out = append(out, line)
		}
	}
	if port == "" {
		return nil, errors.New("webrtc: no audio media section")
	}
	ice := []string{"a=rtcp-mux", "a=ice-ufrag:" + l.Ufrag, "a=ice-pwd:" + l.Pwd}
	for _, c := range l.Candidates {
		ice = append(ice, "a=candidate:"+strings.TrimPrefix(c, "candidate:"))
	}
	out = append(out, "a=mid:"+mid)
	out = append(out, ice...)
	if l.Video {
		out = append(out,
			fmt.Sprintf("m=video %s UDP/TLS/RTP/SAVPF %d", port, VideoPayloadType),
			fmt.Sprintf("a=rtpmap:%d VP8/90000", VideoPayloadType),
			"a=recvonly", "a=mid:1")
		out = append(out, dtls...)
		out = append(out, ice...)
	}
	return []byte(strings.Join(out, "\r\n") + "\r\n"), nil
}

// ParseRemote reads the WebRTC attributes from the peer's SDP. Session-level
// and media-level placements are both accepted (RFC 8839 §5.2, RFC 8122 §5),
// but only the first audio section counts: diago negotiates that one, and
// attributes of another section must not stand in for its missing ones.
func ParseRemote(sdp []byte) (Remote, error) {
	r := scanRemote(sdp)
	if err := r.validate(); err != nil {
		return Remote{}, err
	}
	return r, nil
}

// scanRemote collects the WebRTC attributes from the session section and
// the first audio section.
func scanRemote(sdp []byte) Remote {
	var r Remote
	inSession, inAudio, audioSeen := true, false, false
	for _, line := range splitLines(sdp) {
		if strings.HasPrefix(line, "m=") {
			inSession = false
			inAudio = strings.HasPrefix(line, "m=audio ") && !audioSeen
			if inAudio {
				audioSeen = true
			}
			continue
		}
		if !strings.HasPrefix(line, "a=") || (!inSession && !inAudio) {
			continue
		}
		attr := line[2:]
		name, value, _ := strings.Cut(attr, ":")
		switch name {
		case "ice-ufrag":
			r.Ufrag = strings.TrimSpace(value)
		case "ice-pwd":
			r.Pwd = strings.TrimSpace(value)
		case "candidate":
			r.Candidates = append(r.Candidates, strings.TrimSpace(value))
		case "fingerprint":
			alg, fp, ok := strings.Cut(strings.TrimSpace(value), " ")
			if ok && strings.EqualFold(alg, "sha-256") {
				r.Fingerprint = strings.TrimSpace(fp)
			}
		case "setup":
			r.Setup = strings.TrimSpace(value)
		case "rtcp-mux":
			r.RTCPMux = true
		}
	}
	return r
}

// validate reports what a WebRTC description needs and the SDP lacked.
func (r Remote) validate() error {
	var missing []string
	if r.Ufrag == "" {
		missing = append(missing, "a=ice-ufrag")
	}
	if r.Pwd == "" {
		missing = append(missing, "a=ice-pwd")
	}
	if len(r.Candidates) == 0 {
		missing = append(missing, "a=candidate")
	}
	if r.Fingerprint == "" {
		missing = append(missing, "a=fingerprint (SHA-256)")
	}
	switch r.Setup {
	case SetupActpass, SetupActive, SetupPassive:
	case "":
		missing = append(missing, "a=setup")
	default:
		return fmt.Errorf("webrtc: unknown a=setup value %q", r.Setup)
	}
	if !r.RTCPMux {
		missing = append(missing, "a=rtcp-mux")
	}
	if len(missing) > 0 {
		return fmt.Errorf("webrtc: remote SDP is not a WebRTC description, missing %s", strings.Join(missing, ", "))
	}
	return nil
}

// DTLS setup roles (RFC 8842 §5.5), as carried in a=setup.
const (
	SetupActpass = "actpass"
	SetupActive  = "active"
	SetupPassive = "passive"
)

func splitLines(sdp []byte) []string {
	s := strings.TrimRight(string(sdp), "\r\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, "\r")
	}
	return lines
}
