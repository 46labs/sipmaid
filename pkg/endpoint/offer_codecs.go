package endpoint

import (
	"slices"

	"github.com/emiago/diago/media"

	"github.com/46labs/sipmaid/pkg/sdp"
)

// firstDynamicPT and lastDynamicPT bound the dynamic payload types
// (RFC 3551 §6).
const (
	firstDynamicPT = 96
	lastDynamicPT  = 127
)

// formatIs reports whether f, a format of a peer's description, is codec c
// as diago compares them once a dynamic type is adopted: the encoding name
// in any case, the clock rate and the channel count, one when not given,
// and the same payload type unless both are dynamic.
func formatIs(f sdp.Format, c media.Codec) bool {
	channels, ours := max(f.Channels, 1), max(c.NumChannels, 1)
	if !f.Is(c.Name) || f.Clock != int(c.SampleRate) || channels != ours {
		return false
	}
	return f.PT == c.PayloadType || (f.PT >= firstDynamicPT && c.PayloadType >= firstDynamicPT)
}

// adoptOfferPayloadTypes gives sess's dynamic codecs the payload types and
// encoding names an offer uses for them, so this side answers on the
// offerer's types (RFC 3264 §6.1). diago keeps a remote codec only when it
// equals a local one, payload type included: an opus-only participant
// offered opus on 102 answered no audio codec. A dynamic codec the offer
// does not carry, on a type the offer uses, moves to a free dynamic type.
// The slice is replaced, not edited: a fork may share it with the running
// session.
func adoptOfferPayloadTypes(sess *media.MediaSession, offer []byte) {
	if sess == nil {
		return
	}
	formats := sdp.Formats(offer)
	codecs := slices.Clone(sess.Codecs)
	taken := map[uint8]bool{}
	for _, f := range formats {
		taken[f.PT] = true
	}
	var moved []int
	for i, c := range codecs {
		if c.PayloadType < firstDynamicPT {
			continue
		}
		if j := slices.IndexFunc(formats, func(f sdp.Format) bool { return formatIs(f, c) }); j >= 0 {
			codecs[i].PayloadType, codecs[i].Name = formats[j].PT, formats[j].Name
		} else if taken[c.PayloadType] {
			moved = append(moved, i)
		}
	}
	for _, c := range codecs {
		taken[c.PayloadType] = true
	}
	for _, i := range moved {
		for pt := uint8(firstDynamicPT); pt <= lastDynamicPT; pt++ {
			if !taken[pt] {
				codecs[i].PayloadType, taken[pt] = pt, true
				break
			}
		}
	}
	sess.Codecs = codecs
}

// answerRemoteSDP applies a peer's offer to sess, which answers it, on the
// offer's payload types.
func answerRemoteSDP(sess *media.MediaSession, audio []byte) error {
	adoptOfferPayloadTypes(sess, audio)
	return remoteSDP(sess, audio)
}
