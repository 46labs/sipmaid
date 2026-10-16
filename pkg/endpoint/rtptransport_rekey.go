package endpoint

import (
	"encoding/binary"
	"strconv"
	"strings"

	"github.com/pion/rtp"
	"github.com/pion/srtp/v3"
)

// heldKey is the remote key diago decrypts with and how far each SSRC's
// SRTP and SRTCP index reached under it, through the peer's packets and the
// ones re-encrypted toward diago. A fresh context for the key starts there,
// so it neither loses diago's rollover counter nor repeats an index.
type heldKey struct {
	inline string
	mkiLen int
	rtp    map[uint32]uint64 // highest packet index (RFC 3711 §3.3.1)
	rtcp   map[uint32]uint32 // highest SRTCP index
}

func newHeldKey(inline string) *heldKey {
	return &heldKey{inline: inline, mkiLen: sdesMKILen(inline), rtp: map[uint32]uint64{}, rtcp: map[uint32]uint32{}}
}

// sawRTP records seq on ssrc at the index it estimates; a late packet
// leaves the highest as it was.
func (k *heldKey) sawRTP(ssrc uint32, seq uint16) {
	high, ok := k.rtp[ssrc]
	if !ok {
		k.rtp[ssrc] = uint64(seq)
		return
	}
	if i := uint64(nextROC(uint32(high>>16), uint16(high), seq))<<16 | uint64(seq); i > high {
		k.rtp[ssrc] = i
	}
}

func (k *heldKey) sawRTCP(ssrc, index uint32) {
	k.rtcp[ssrc] = max(k.rtcp[ssrc], index)
}

// rocFor is the rollover counter for seq on ssrc after the highest index
// seen; false for an SSRC never seen.
func (k *heldKey) rocFor(ssrc uint32, seq uint16) (uint32, bool) {
	high, ok := k.rtp[ssrc]
	return nextROC(uint32(high>>16), uint16(high), seq), ok
}

// seedRTP gives ctx, keyed with k, the rollover counter for seq on ssrc
// when ctx has not seen ssrc yet. The packet must have authenticated.
func (k *heldKey) seedRTP(ctx *srtp.Context, ssrc uint32, seq uint16) {
	if _, known := ctx.ROC(ssrc); known {
		return
	}
	if roc, ok := k.rocFor(ssrc, seq); ok {
		ctx.SetROC(ssrc, roc)
	}
}

// seedVerifier is seedRTP for a verifier, on a packet not yet
// authenticated: the counter is tried on a copy of the key first, so a
// forged or stale packet cannot set it.
func (k *heldKey) seedVerifier(ctx *srtp.Context, data []byte, h rtp.Header, profile srtp.ProtectionProfile) {
	if _, known := ctx.ROC(h.SSRC); known {
		return
	}
	roc, ok := k.rocFor(h.SSRC, h.SequenceNumber)
	trial := sdesContextFor(k.inline, profile)
	if !ok || trial == nil {
		return
	}
	trial.SetROC(h.SSRC, roc)
	if _, err := trial.DecryptRTP(nil, data, nil); err == nil {
		ctx.SetROC(h.SSRC, roc)
	}
}

// seedRTCP starts ctx's SRTCP index on ssrc past the highest used.
func (k *heldKey) seedRTCP(ctx *srtp.Context, ssrc uint32) {
	index, ok := k.rtcp[ssrc]
	if _, known := ctx.Index(ssrc); known || !ok {
		return
	}
	ctx.SetIndex(ssrc, index)
}

// nextROC is the rollover counter diago infers for seq after last under roc
// (RFC 3711 Appendix A).
func nextROC(roc uint32, last, seq uint16) uint32 {
	switch {
	case last >= 1<<15 && seq < last-1<<15:
		return roc + 1
	case last < 1<<15 && seq > last+1<<15 && roc > 0:
		return roc - 1
	}
	return roc
}

// srtcpIndex reads an SRTCP packet's index (RFC 3711 §3.4), which precedes
// the MKI and the authentication tag.
func srtcpIndex(data []byte, profile srtp.ProtectionProfile, mkiLen int) (ssrc, index uint32, ok bool) {
	tag, err := profile.AuthTagRTCPLen()
	at := len(data) - tag - mkiLen - 4
	if err != nil || len(data) < 8 || at < 8 {
		return 0, 0, false
	}
	return binary.BigEndian.Uint32(data[4:]), binary.BigEndian.Uint32(data[at:]) &^ (1 << 31), true
}

// sdesMKILen is the MKI length in an RFC 4568 key parameter, 0 for none.
func sdesMKILen(inline string) int {
	parts := strings.Split(inline, "|")
	if mki := parts[len(parts)-1]; len(parts) > 1 && strings.Contains(mki, ":") {
		_, size, _ := strings.Cut(mki, ":")
		n, _ := strconv.Atoi(size)
		return n
	}
	return 0
}
