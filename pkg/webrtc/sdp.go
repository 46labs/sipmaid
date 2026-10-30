package webrtc

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/46labs/sipmaid/pkg/sdp"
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

// iceOptions declares RFC 8445 compliance, which an agent MUST send
// (RFC 8445 §10, RFC 8839 §5.6).
const iceOptions = "a=ice-options:ice2"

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
	// Lite is a=ice-lite: the peer answers checks but never sends them, so
	// this full agent controls (RFC 8445 §6.1.1).
	Lite bool
}

// Decorate rewrites a diago DTLS-SRTP offer or answer into a WebRTC one:
// the UDP/TLS/RTP/SAVPF profile, a=rtcp-mux, a=mid:0 under a=group:BUNDLE,
// the ICE attributes, and with l.Video a bundled recvonly video section
// repeating the transport attributes. Dynamic payload types in 64..95 are refused:
// with RTCP on the RTP port they are indistinguishable from RTCP (RFC 5761
// §4), and the demux relies on that rule being exact.
func Decorate(body []byte, l Local) ([]byte, error) {
	if l.Ufrag == "" || l.Pwd == "" || len(l.Candidates) == 0 {
		return nil, errors.New("webrtc: local ICE credentials or candidates missing")
	}
	session, sections := sdp.Split(body)
	var audio *sdp.Section
	for i := range sections {
		switch s := &sections[i]; {
		case s.Media() != "audio":
			return nil, fmt.Errorf("webrtc: unsupported media section %q", "m="+s.Line)
		case audio != nil:
			return nil, errors.New("webrtc: more than one audio media section")
		default:
			audio = s
		}
	}
	if audio == nil {
		return nil, errors.New("webrtc: no audio media section")
	}
	fields := strings.Fields(audio.Line)
	if len(fields) < 4 {
		return nil, fmt.Errorf("webrtc: malformed media line %q", "m="+audio.Line)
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
	audio.Line = strings.Join(fields, " ")

	mid := l.Mid
	if mid == "" {
		mid = "0"
	}
	bundle := "a=group:BUNDLE " + mid
	if l.Video {
		bundle += " 1"
	}
	if i := slices.IndexFunc(session, func(l string) bool { return strings.HasPrefix(l, "t=") }); i >= 0 {
		session = slices.Insert(session, i+1, bundle)
	}
	ice := []string{"a=rtcp-mux", "a=ice-ufrag:" + l.Ufrag, "a=ice-pwd:" + l.Pwd, iceOptions}
	for _, c := range l.Candidates {
		ice = append(ice, "a=candidate:"+strings.TrimPrefix(c, "candidate:"))
	}
	// a=setup and a=fingerprint, repeated in the video section.
	dtls := slices.DeleteFunc(slices.Concat(session, audio.Attrs), func(l string) bool {
		return !strings.HasPrefix(l, "a=setup:") && !strings.HasPrefix(l, "a=fingerprint:")
	})
	audio.Attrs = append(audio.Attrs, "a=mid:"+mid)
	audio.Attrs = append(audio.Attrs, ice...)
	if l.Video {
		video := sdp.Section{Index: 1, Line: fmt.Sprintf("video %s UDP/TLS/RTP/SAVPF %d", fields[1], VideoPayloadType)}
		video.Attrs = append(video.Attrs, fmt.Sprintf("a=rtpmap:%d VP8/90000", VideoPayloadType), "a=recvonly", "a=mid:1")
		video.Attrs = append(video.Attrs, dtls...)
		video.Attrs = append(video.Attrs, ice...)
		sections = append(sections, video)
	}
	return sdp.Join(session, sections), nil
}

// ParseRemote reads the WebRTC attributes from the peer's SDP. Session-level
// and media-level placements are both accepted (RFC 8839 §5.2, RFC 8122 §5),
// but only the audio section counts: diago negotiates that one, and
// attributes of another section must not stand in for its missing ones.
func ParseRemote(body []byte) (Remote, error) {
	r := scanRemote(body)
	if err := r.validate(); err != nil {
		return Remote{}, err
	}
	return r, nil
}

// scanRemote collects the WebRTC attributes in force for the audio section.
func scanRemote(body []byte) Remote {
	var r Remote
	for _, line := range sdp.Scope(body) {
		attr, ok := strings.CutPrefix(line, "a=")
		if !ok {
			continue
		}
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
		case "ice-lite":
			r.Lite = true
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

// DecorateICE adds this endpoint's ICE credentials and host candidates to
// the audio section of a plain RTP or SDES description (`ice=true`), keeping
// its profile; a=rtcp-mux comes from rtcp_mux=true.
func DecorateICE(body []byte, l Local) ([]byte, error) {
	if l.Ufrag == "" || l.Pwd == "" || len(l.Candidates) == 0 {
		return nil, errors.New("ice: local ICE credentials or candidates missing")
	}
	_, sections := sdp.Split(body)
	if _, ok := sdp.Audio(sections); !ok {
		return nil, errors.New("ice: no audio media section")
	}
	attrs := []string{"a=ice-ufrag:" + l.Ufrag, "a=ice-pwd:" + l.Pwd, iceOptions}
	for _, c := range l.Candidates {
		attrs = append(attrs, "a=candidate:"+strings.TrimPrefix(c, "candidate:"))
	}
	return sdp.EditAudio(body, func(s *sdp.Section) { s.Attrs = append(s.Attrs, attrs...) }), nil
}

// ParseRemoteICE reads the ICE attributes of a plain RTP peer's description:
// credentials, candidates, and a=rtcp-mux, since the leg runs one component.
func ParseRemoteICE(body []byte) (Remote, error) {
	r := scanRemote(body)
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
	if !r.RTCPMux {
		missing = append(missing, "a=rtcp-mux (one ICE component)")
	}
	if len(missing) > 0 {
		return Remote{}, fmt.Errorf("ice: remote SDP missing %s", strings.Join(missing, ", "))
	}
	// The leg carries clear RTP: a secure profile has no key here.
	_, sections := sdp.Split(body)
	if audio, ok := sdp.Audio(sections); ok && audio.Proto() != "RTP/AVP" {
		return Remote{}, fmt.Errorf("ice: remote audio profile %q, the leg carries RTP/AVP", audio.Proto())
	}
	return r, nil
}

// DTLS setup roles (RFC 8842 §5.5), as carried in a=setup.
const (
	SetupActpass = "actpass"
	SetupActive  = "active"
	SetupPassive = "passive"
)
