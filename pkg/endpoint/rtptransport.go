package endpoint

import (
	"encoding/base64"
	"encoding/binary"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/srtp/v3"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/rtpmux"
)

// rtpTransport owns a plain RTP call's sockets: RTP on port P, RTCP on P+1.
// With rtcp-mux (RFC 5761) RTCP is also accepted on P, and once the
// committed remote description carries a=rtcp-mux it goes out on P too.
// With SDES it checks every inbound datagram against the committed remote
// key, independently of diago.
type rtpTransport struct {
	pair      *rtpmux.Pair
	rtp, rtcp *net.UDPConn
	mux       bool
	silent    bool // rtcp=off: RTCP writes go nowhere
	active    atomic.Bool
	onRTPPort atomic.Int64 // RTCP that arrived on the RTP port

	srtpProfile srtp.ProtectionProfile // 0 without SDES
	verifyMu    sync.Mutex
	verify      *srtp.Context // the committed remote key; nil before one
	srtp        mediapkg.SRTPCounts

	cont *mediapkg.Continuity // rtp_continuous; nil when not tracked
}

// transportConfig is what a call's transport does beyond plain RTP.
type transportConfig struct {
	mux, silent, track bool
	profile            srtp.ProtectionProfile // SDES; 0 without
}

// newRTPTransport binds P and P+1 on ip.
func newRTPTransport(ip net.IP, cfg transportConfig) (*rtpTransport, error) {
	var rtp, rtcp *net.UDPConn
	var err error
	for range 16 {
		if rtp, err = net.ListenUDP("udp", &net.UDPAddr{IP: ip}); err != nil {
			return nil, err
		}
		port := rtp.LocalAddr().(*net.UDPAddr).Port
		if rtcp, err = net.ListenUDP("udp", &net.UDPAddr{IP: ip, Port: port + 1}); err == nil {
			break
		}
		_ = rtp.Close()
	}
	if err != nil {
		return nil, err
	}
	m := &rtpTransport{rtp: rtp, rtcp: rtcp, mux: cfg.mux, silent: cfg.silent, srtpProfile: cfg.profile}
	if cfg.track {
		m.cont = &mediapkg.Continuity{}
	}
	m.pair = rtpmux.New(rtp.LocalAddr(), m, func() {
		_ = m.rtp.Close()
		_ = m.rtcp.Close()
	})
	go m.read(rtp, true)
	go m.read(rtcp, false)
	return m, nil
}

func (m *rtpTransport) read(conn *net.UDPConn, rtpPort bool) {
	buf := make([]byte, 2048)
	for {
		n, from, err := conn.ReadFrom(buf)
		at := time.Now()
		if err != nil {
			_ = m.pair.Close()
			return
		}
		data := make([]byte, n)
		copy(data, buf[:n])
		isRTCP := !rtpPort || rtpmux.IsRTCP(data)
		var h rtp.Header
		if m.check(data, isRTCP) && !isRTCP && m.cont != nil {
			if _, err := h.Unmarshal(data); err == nil {
				m.cont.Packet(h, at)
			}
		}
		switch {
		case !rtpPort:
			m.pair.DeliverRTCP(data, from)
		case isRTCP:
			m.onRTPPort.Add(1)
			m.pair.DeliverRTCP(data, from)
		default:
			m.pair.DeliverRTP(data, from)
		}
	}
}

// check counts a datagram as authenticated under the committed remote key
// or not, decrypting a copy: diago decrypts the original. It reports a
// datagram to trust: authenticated, or any without SDES.
func (m *rtpTransport) check(data []byte, isRTCP bool) bool {
	m.verifyMu.Lock()
	defer m.verifyMu.Unlock()
	if m.verify == nil {
		return m.srtpProfile == 0
	}
	var err error
	if isRTCP {
		_, err = m.verify.DecryptRTCP(nil, data, nil)
	} else {
		_, err = m.verify.DecryptRTP(nil, data, nil)
	}
	switch {
	case isRTCP && err == nil:
		m.srtp.RTCPOK++
	case isRTCP:
		m.srtp.RTCPBad++
	case err == nil:
		m.srtp.RTPOK++
	default:
		m.srtp.RTPBad++
	}
	return err == nil
}

func (m *rtpTransport) WriteRTP(p []byte, addr net.Addr) (int, error) { return m.rtp.WriteTo(p, addr) }

// WriteRTCP sends on the RTP socket while mux is active. diago addresses
// RTCP to the peer's RTP port+1, so the muxed write goes to port-1.
func (m *rtpTransport) WriteRTCP(p []byte, addr net.Addr) (int, error) {
	if m.silent {
		return len(p), nil
	}
	if ua, ok := addr.(*net.UDPAddr); ok && m.active.Load() {
		rtpAddr := *ua
		rtpAddr.Port--
		return m.rtp.WriteTo(p, &rtpAddr)
	}
	return m.rtcp.WriteTo(p, addr)
}

func (m *rtpTransport) SetWriteDeadline(t time.Time) error {
	_ = m.rtcp.SetWriteDeadline(t)
	return m.rtp.SetWriteDeadline(t)
}

// follow takes mux and the SDES key from a committed remote description; a
// re-INVITE that rekeys starts a new verifier.
func (m *rtpTransport) follow(remote []byte) {
	if m == nil {
		return
	}
	m.active.Store(m.mux && mediapkg.HasSDPRTCPMux(remote))
	if m.cont != nil {
		m.cont.SetPayloads(mediapkg.PayloadClocks(remote))
	}
	if m.srtpProfile == 0 {
		return
	}
	ctx := sdesContext(remote, m.srtpProfile)
	m.verifyMu.Lock()
	m.verify = ctx
	m.verifyMu.Unlock()
}

// takeContinuity returns the continuity window since the last take; false
// when the call is not tracked.
func (m *rtpTransport) takeContinuity() (mediapkg.ContinuityWindow, bool) {
	if m == nil || m.cont == nil {
		return mediapkg.ContinuityWindow{}, false
	}
	return m.cont.Take(), true
}

// sendsRTCP reports whether RTCP reaches the wire; true without a transport.
func (m *rtpTransport) sendsRTCP() bool { return m == nil || !m.silent }

func (m *rtpTransport) srtpCounts() mediapkg.SRTPCounts {
	if m == nil {
		return mediapkg.SRTPCounts{}
	}
	m.verifyMu.Lock()
	defer m.verifyMu.Unlock()
	return m.srtp
}

// sdesContext keys a context from the first a=crypto line of profile, as
// diago picks it, reading the full RFC 4568 §9.2 key parameter.
func sdesContext(audio []byte, profile srtp.ProtectionProfile) *srtp.Context {
	for _, line := range strings.Split(string(audio), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || !strings.HasPrefix(f[0], "a=crypto:") || srtpSuites[f[1]] != profile {
			continue
		}
		inline, _ := strings.CutPrefix(f[2], "inline:")
		parts := strings.Split(inline, "|") // key[|lifetime][|MKI:length]
		key, err := base64.StdEncoding.DecodeString(parts[0])
		keyLen, _ := profile.KeyLen()
		saltLen, _ := profile.SaltLen()
		if err != nil || len(key) != keyLen+saltLen {
			return nil
		}
		var opts []srtp.ContextOption
		if mki := parts[len(parts)-1]; len(parts) > 1 && strings.Contains(mki, ":") {
			value, size, _ := strings.Cut(mki, ":")
			v, verr := strconv.ParseUint(value, 10, 64)
			n, nerr := strconv.Atoi(size)
			if verr != nil || nerr != nil || n < 1 || n > 8 {
				return nil
			}
			indicator := binary.BigEndian.AppendUint64(nil, v)[8-n:]
			opts = append(opts, srtp.MasterKeyIndicator(indicator))
		}
		ctx, err := srtp.CreateContext(key[:keyLen], key[keyLen:], profile, opts...)
		if err != nil {
			return nil
		}
		return ctx
	}
	return nil
}

// srtpSuites names the SDES suites (RFC 4568, RFC 6188, RFC 7714), with
// diago's spelling of the AES-256 one.
var srtpSuites = map[string]srtp.ProtectionProfile{
	"AES_CM_128_HMAC_SHA1_80": srtp.ProtectionProfileAes128CmHmacSha1_80,
	"AES_CM_128_HMAC_SHA1_32": srtp.ProtectionProfileAes128CmHmacSha1_32,
	"AES_256_CM_HMAC_SHA1_80": srtp.ProtectionProfileAes256CmHmacSha1_80,
	"AES_CM_256_HMAC_SHA1_80": srtp.ProtectionProfileAes256CmHmacSha1_80,
	"AES_256_CM_HMAC_SHA1_32": srtp.ProtectionProfileAes256CmHmacSha1_32,
	"AEAD_AES_128_GCM":        srtp.ProtectionProfileAeadAes128Gcm,
	"AEAD_AES_256_GCM":        srtp.ProtectionProfileAeadAes256Gcm,
}

var sdesLifetime = regexp.MustCompile(`(a=crypto:\S+ \S+ inline:[^|\s]+)\|[^|:\s]+`)

// sdesKeysForDiago drops the lifetime from each a=crypto key: diago
// base64-decodes everything after inline:, so `inline:KEY|2^31` fails it.
// An MKI stays: diago has none, so that call fails at setup rather than
// decrypting nothing.
func sdesKeysForDiago(audio []byte) []byte {
	return sdesLifetime.ReplaceAll(audio, []byte("$1"))
}

var _ rtpmux.Writer = (*rtpTransport)(nil)
