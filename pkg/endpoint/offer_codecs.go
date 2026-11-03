package endpoint

import (
	"slices"
	"strings"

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
// offer's payload types. telephone-event is taken in diago's spelling: diago
// keeps a remote codec only under its exact name, and tells events from
// audio by that one (codec.go).
func answerRemoteSDP(sess *media.MediaSession, audio []byte) error {
	audio = sdp.EditAudio(audio, func(s *sdp.Section) {
		for _, f := range s.Formats() {
			if f.Is(media.CodecTelephoneEvent8000.Name) && f.Name != media.CodecTelephoneEvent8000.Name {
				f.Name = media.CodecTelephoneEvent8000.Name
				s.SetFormat(f)
			}
		}
	})
	adoptOfferPayloadTypes(sess, audio)
	return remoteSDP(sess, audio)
}

// renderSDP is sess's description as diago renders it, each payload type's
// a=rtpmap and a=fmtp those diago gives the codec holding it on its own type:
// diago writes 96 as opus and 101 as telephone-event whatever holds them
// (generateSDPForAudio), and an adopted or moved type may be either.
func renderSDP(sess *media.MediaSession) []byte {
	codecs := sess.Codecs
	return sdp.EditAudio(sess.LocalSDP(), func(s *sdp.Section) {
		for _, f := range s.Formats() {
			i := slices.IndexFunc(codecs, func(c media.Codec) bool { return c.PayloadType == f.PT })
			if i < 0 {
				continue
			}
			if want := codecFormat(codecs[i]); f != want {
				s.SetFormat(want)
			}
		}
	})
}

// codecFormat is c's format with the fmtp diago gives its own opus and
// telephone-event.
func codecFormat(c media.Codec) sdp.Format {
	f := sdp.Format{PT: c.PayloadType, Name: c.Name, Clock: int(c.SampleRate)}
	if c.NumChannels > 1 {
		f.Channels = c.NumChannels
	}
	switch strings.ToLower(c.Name) {
	case "opus":
		f.Fmtp = "useinbandfec=0"
	case "telephone-event":
		f.Fmtp = "0-16"
	}
	return f
}
