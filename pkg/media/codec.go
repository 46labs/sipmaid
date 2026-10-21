package media

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/types"
)

// PayloadTable is how one RTP direction carries a codec: the payload types
// of the codec asserted, and those that are not audio (comfort noise,
// telephone-event, bundled video).
type PayloadTable struct {
	Want, Skip []uint8
}

// CodecPT is a negotiated codec's name and payload type.
type CodecPT struct {
	Name        string
	PayloadType uint8
}

// TableFromCodecs builds name's table from a committed codec list, plus the
// payload types of video bundled with the audio.
func TableFromCodecs(name string, codecs []CodecPT, bundled []uint8) PayloadTable {
	var t PayloadTable
	for _, c := range codecs {
		switch {
		case strings.EqualFold(c.Name, name):
			t.Want = append(t.Want, c.PayloadType)
		case strings.EqualFold(c.Name, "telephone-event"), strings.EqualFold(c.Name, "CN"):
			t.Skip = append(t.Skip, c.PayloadType)
		}
	}
	t.Skip = append(append(t.Skip, payloadTypeCN), bundled...)
	return t
}

// TableFromSDP builds name's table from a description's audio section, by
// rtpmap or static assignment.
func TableFromSDP(name string, body []byte) PayloadTable {
	t := PayloadTable{Skip: []uint8{payloadTypeCN}}
	for _, f := range sdp.Formats(body) {
		switch {
		case f.Is(name):
			t.Want = append(t.Want, f.PT)
		case f.Is("CN"), f.Is("telephone-event"):
			t.Skip = append(t.Skip, f.PT)
		}
	}
	t.Skip = append(t.Skip, BundledFormats(body)...)
	return t
}

// EvaluateRTPCodec checks `rtp_codec=name`: all audio received matched recv,
// all sent matched sent, and some went each way. Payload numbers are the
// receiver's (RFC 3264 §5.1), so the tables may differ.
func EvaluateRTPCodec(name string, stats Stats, recvT, sentT PayloadTable) assert.Result {
	rule := types.AssertRule{Domain: types.AssertMedia, Subject: "rtp_codec", Operator: types.AssertEquals, Value: name}
	if strings.EqualFold(name, "telephone-event") || strings.EqualFold(name, "CN") {
		return assert.Result{Rule: rule, Error: name + " is not an audio codec; rtp_codec ignores it"}
	}
	if len(recvT.Want) == 0 || len(sentT.Want) == 0 {
		return assert.Result{Rule: rule, Error: fmt.Sprintf("codec %q is not negotiated", name)}
	}
	recv, recvOther := audioCounts(stats.PayloadRecv, recvT.Want, recvT.Skip)
	sent, sentOther := audioCounts(stats.PayloadSent, sentT.Want, sentT.Skip)
	actual := fmt.Sprintf("recv %s, sent %s", describe(stats.PayloadRecv), describe(stats.PayloadSent))
	switch {
	case recvOther > 0:
		return assert.Result{Rule: rule, Actual: actual, Error: fmt.Sprintf("received audio on payload types other than %s %v", name, recvT.Want)}
	case sentOther > 0:
		return assert.Result{Rule: rule, Actual: actual, Error: fmt.Sprintf("sent audio on payload types other than %s %v", name, sentT.Want)}
	case recv == 0:
		return assert.Result{Rule: rule, Actual: actual, Error: fmt.Sprintf("no %s audio received", name)}
	case sent == 0:
		return assert.Result{Rule: rule, Actual: actual, Error: fmt.Sprintf("no %s audio sent", name)}
	}
	return assert.Result{Rule: rule, Passed: true, Actual: actual}
}

// BundledFormats lists the payload types of body's active non-audio
// sections that share the audio transport: on the audio port, or in a
// BUNDLE group with the audio mid. A type the audio line lists is audio.
func BundledFormats(body []byte) []uint8 {
	session, sections := sdp.Split(body)
	audio, ok := sdp.Audio(sections)
	if !ok {
		return nil
	}
	var groups [][]string
	for _, l := range session {
		if rest, ok := strings.CutPrefix(l, "a=group:BUNDLE"); ok {
			groups = append(groups, strings.Fields(rest))
		}
	}
	bundled := func(s sdp.Section) bool {
		if s.Port() == audio.Port() {
			return true
		}
		for _, g := range groups {
			if slices.Contains(g, s.Mid()) && slices.Contains(g, audio.Mid()) {
				return true
			}
		}
		return false
	}
	isAudioPT := func(pt uint8) bool {
		return slices.ContainsFunc(audio.Formats(), func(f sdp.Format) bool { return f.PT == pt })
	}
	var out []uint8
	for _, s := range sections {
		if s.Media() == "audio" || s.Port() == "0" || !bundled(s) {
			continue
		}
		for _, f := range s.Formats() {
			if !isAudioPT(f.PT) {
				out = append(out, f.PT)
			}
		}
	}
	return out
}

// audioCounts splits counts into packets on want and audio packets on any
// other type, ignoring skip.
func audioCounts(counts map[uint8]int, want, skip []uint8) (matched, other int) {
	for pt, n := range counts {
		switch {
		case slices.Contains(skip, pt):
		case slices.Contains(want, pt):
			matched += n
		default:
			other += n
		}
	}
	return matched, other
}

func describe(counts map[uint8]int) string {
	if len(counts) == 0 {
		return "none"
	}
	var parts []string
	for _, pt := range slices.Sorted(maps.Keys(counts)) {
		parts = append(parts, fmt.Sprintf("PT %d:%d", pt, counts[pt]))
	}
	return strings.Join(parts, " ")
}
