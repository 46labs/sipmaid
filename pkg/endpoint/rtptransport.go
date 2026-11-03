package endpoint

import (
	"encoding/base64"
	"encoding/binary"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/srtp/v3"

	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/rtpmux"
	"github.com/46labs/sipmaid/pkg/sdp"
)

// rtpTransport owns a plain RTP call's sockets: RTP on port P, RTCP on P+1.
// With rtcp-mux (RFC 5761) RTCP is also accepted on P, and once the
// committed remote description carries a=rtcp-mux it goes out on P too.
// With SDES it checks every inbound datagram against the committed remote
// key, independently of diago. A peer that changes its key while diago keeps
// the one it was set up with has each datagram re-encrypted under diago's.
type rtpTransport struct {
	pair      *rtpmux.Pair
	rtp, rtcp *net.UDPConn
	mux       bool
	silent    bool        // rtcp=off: RTCP writes go nowhere
	ledger    *SendLedger // the run's sends' lateness (send_lateness.go)
	active    atomic.Bool
	onRTPPort atomic.Int64 // RTCP that arrived on the RTP port

	srtpProfile srtp.ProtectionProfile // 0 without SDES
	verifyMu    sync.Mutex
	verify      *srtp.Context // the committed remote key; nil before one
	verifyKey   string
	// held is the remote key diago decrypts with; out re-encrypts toward it
	// while the committed key differs (rtptransport_rekey.go).
	held *heldKey
	out  *srtp.Context
	srtp mediapkg.SRTPCounts

	cont *mediapkg.Continuity // rtp_continuous; nil when not tracked
}

// transportConfig is what a call's transport does beyond plain RTP.
type transportConfig struct {
	mux, silent, track bool
	profile            srtp.ProtectionProfile // SDES; 0 without
	ledger             *SendLedger            // the run's; nil records nothing
}

// newRTPTransport binds P and P+1 on ip.
func newRTPTransport(ip net.IP, cfg transportConfig) (*rtpTransport, error) {
	var rtpConn, rtcpConn *net.UDPConn
	var err error
	for range 16 {
		if rtpConn, err = net.ListenUDP("udp", &net.UDPAddr{IP: ip}); err != nil {
			return nil, err
		}
		port := rtpConn.LocalAddr().(*net.UDPAddr).Port
		if rtcpConn, err = net.ListenUDP("udp", &net.UDPAddr{IP: ip, Port: port + 1}); err == nil {
			break
		}
		_ = rtpConn.Close()
	}
	if err != nil {
		return nil, err
	}
	for _, c := range []*net.UDPConn{rtpConn, rtcpConn} {
		if err := enableRxStamps(c); err != nil {
			_ = rtpConn.Close()
			_ = rtcpConn.Close()
			return nil, err
		}
	}
	m := &rtpTransport{rtp: rtpConn, rtcp: rtcpConn, mux: cfg.mux, silent: cfg.silent, srtpProfile: cfg.profile, ledger: cfg.ledger}
	if cfg.track {
		m.cont = &mediapkg.Continuity{}
	}
	m.pair = rtpmux.New(rtpConn.LocalAddr(), m, func() {
		_ = m.rtp.Close()
		_ = m.rtcp.Close()
	})
	go m.read(rtpConn, true)
	go m.read(rtcpConn, false)
	return m, nil
}

func (m *rtpTransport) read(conn *net.UDPConn, rtpPort bool) {
	buf := make([]byte, 2048)
	oob := make([]byte, rxStampOOB)
	for {
		n, from, at, err := readStamped(conn, buf, oob)
		if err != nil {
			_ = m.pair.Close()
			return
		}
		data := make([]byte, n)
		copy(data, buf[:n])
		// RTCP shares the RTP port only under rtcp-mux; otherwise an RTP packet
		// whose marker and payload type read as an RTCP type stays RTP.
		isRTCP := !rtpPort || (m.mux && rtpmux.IsRTCP(data))
		var h rtp.Header
		data, ok := m.check(data, isRTCP)
		if data == nil {
			continue
		}
		if ok && !isRTCP && m.cont != nil {
			if _, err := h.Unmarshal(data); err == nil {
				m.cont.Packet(h, at, m.ledger.lateness(h))
			}
		}
		switch {
		case !rtpPort:
			m.pair.DeliverRTCP(data, from, at)
		case isRTCP:
			m.onRTPPort.Add(1)
			m.pair.DeliverRTCP(data, from, at)
		default:
			m.pair.DeliverRTP(data, from, at)
		}
	}
}

// check counts every RTP datagram, and a datagram as authenticated under the
// committed remote key or not, decrypting a copy: diago decrypts the
// original. It reports a
// datagram to trust: authenticated, or any without SDES. While the committed
// key is not diago's, it returns the datagram re-encrypted under diago's, or
// nil for one that fails: diago cannot tell it from the peer's.
func (m *rtpTransport) check(data []byte, isRTCP bool) ([]byte, bool) {
	m.verifyMu.Lock()
	defer m.verifyMu.Unlock()
	if !isRTCP {
		m.srtp.RTP++
	}
	if m.verify == nil {
		return data, m.srtpProfile == 0
	}
	var h rtp.Header
	underHeld := m.held != nil && m.verifyKey == m.held.inline
	if !isRTCP {
		if _, err := h.Unmarshal(data); err == nil && underHeld {
			m.held.seedVerifier(m.verify, data, h, m.srtpProfile)
		}
	}
	var plain []byte
	var err error
	if isRTCP {
		plain, err = m.verify.DecryptRTCP(nil, data, nil)
	} else {
		plain, err = m.verify.DecryptRTP(nil, data, nil)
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
	if m.out == nil {
		if err == nil && underHeld {
			m.sawHeld(data, h, isRTCP)
		}
		return data, err == nil
	}
	if err != nil {
		return nil, false
	}
	if isRTCP {
		if len(plain) >= 8 {
			m.held.seedRTCP(m.out, binary.BigEndian.Uint32(plain[4:]))
		}
		data, err = m.out.EncryptRTCP(nil, plain, nil)
	} else {
		m.held.seedRTP(m.out, h.SSRC, h.SequenceNumber)
		data, err = m.out.EncryptRTP(nil, plain, nil)
	}
	if err != nil {
		return nil, false
	}
	m.sawHeld(data, h, isRTCP)
	return data, true
}

// sawHeld records a datagram under the held key, the peer's or one
// re-encrypted toward diago.
func (m *rtpTransport) sawHeld(data []byte, h rtp.Header, isRTCP bool) {
	if !isRTCP {
		m.held.sawRTP(h.SSRC, h.SequenceNumber)
		return
	}
	if ssrc, index, ok := srtcpIndex(data, m.srtpProfile, m.held.mkiLen); ok {
		m.held.sawRTCP(ssrc, index)
	}
}

func (m *rtpTransport) WriteRTP(p []byte, addr net.Addr) (int, error) {
	m.ledger.stamp(p)
	return m.rtp.WriteTo(p, addr)
}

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

// SetWriteDeadline sets the RTP socket's deadline for RTP, and the RTCP
// socket's for RTCP. Muxed RTCP writes on the RTP socket, so only the RTCP
// side's own check (rtpmux side.WriteTo) stops it.
func (m *rtpTransport) SetWriteDeadline(rtcp bool, t time.Time) error {
	if rtcp {
		return m.rtcp.SetWriteDeadline(t)
	}
	return m.rtp.SetWriteDeadline(t)
}

// follow takes mux and the SDES key from a remote description diago's
// session applied; a re-INVITE that rekeys starts a new verifier.
func (m *rtpTransport) follow(remote []byte) {
	if m == nil {
		return
	}
	m.active.Store(m.mux && sdp.Has(remote, "a=rtcp-mux"))
	if m.cont != nil {
		m.cont.SetPayloads(mediapkg.PayloadClocks(remote))
	}
	if m.srtpProfile == 0 {
		return
	}
	key := sdesInline(remote, m.srtpProfile)
	m.verifyMu.Lock()
	defer m.verifyMu.Unlock()
	m.held, m.out = newHeldKey(key), nil
	m.verify, m.verifyKey = sdesContext(remote, m.srtpProfile), key
}

// negotiate takes the selected a=crypto line of a remote description
// committed while diago keeps its session, and with it the key it was set up
// with: a kept-key exchange. A key the peer changed is checked from here on
// and re-encrypted under diago's until diago takes a new session; a peer back
// on diago's key stays re-encrypted, as the re-encrypted SRTCP moved diago's
// index past the peer's.
func (m *rtpTransport) negotiate(c sdp.Crypto) {
	if m == nil || m.srtpProfile == 0 {
		return
	}
	key := ""
	if sdp.Suites[c.Suite].Profile == m.srtpProfile {
		key = sdesKeyID(c)
	}
	m.verifyMu.Lock()
	defer m.verifyMu.Unlock()
	switch {
	case key == m.verifyKey:
		return
	case m.held != nil && m.out == nil:
		m.out = sdesContextFor(m.held.inline, m.srtpProfile)
	}
	m.verify, m.verifyKey = sdesContextFor(key, m.srtpProfile), key
}

// takeContinuity returns the continuity window since the last take; false
// when the call is not tracked.
func (m *rtpTransport) takeContinuity() (mediapkg.ContinuityWindow, bool) {
	if m == nil || m.cont == nil {
		return mediapkg.ContinuityWindow{}, false
	}
	return m.cont.Take(), true
}

// markGap opens rtp_max_gap's window; takeGap closes it at end. False when
// the call is not tracked.
func (m *rtpTransport) markGap() {
	if m != nil && m.cont != nil {
		m.cont.MarkGap()
	}
}

func (m *rtpTransport) takeGap(end time.Time) (mediapkg.GapWindow, bool) {
	if m == nil || m.cont == nil {
		return mediapkg.GapWindow{}, false
	}
	return m.cont.TakeGap(end), true
}

// sources is every SSRC the call received so far; false when not tracked.
func (m *rtpTransport) sources() ([]mediapkg.SSRCCount, bool) {
	if m == nil || m.cont == nil {
		return nil, false
	}
	return m.cont.Sources(), true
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

// sdesInline is the key of the first a=crypto line of profile, as diago
// picks it, without the lifetime: the key and MKI that identify it. Empty
// for none.
func sdesInline(audio []byte, profile srtp.ProtectionProfile) string {
	for _, c := range sdp.Cryptos(audio) {
		if c.Key != "" && sdp.Suites[c.Suite].Profile == profile {
			return sdesKeyID(c)
		}
	}
	return ""
}

// sdesKeyID is what identifies c's key: the key with its MKI, as
// key[|MKI:length]; "" for a line without a key.
func sdesKeyID(c sdp.Crypto) string {
	if c.Key != "" && c.MKI != "" {
		return c.Key + "|" + c.MKI
	}
	return c.Key
}

// sdesContext keys a context from the first a=crypto line of profile, as
// diago picks it.
func sdesContext(audio []byte, profile srtp.ProtectionProfile) *srtp.Context {
	return sdesContextFor(sdesInline(audio, profile), profile)
}

// sdesContextFor keys a context from a key identity (sdesKeyID).
func sdesContextFor(inline string, profile srtp.ProtectionProfile) *srtp.Context {
	if inline == "" {
		return nil
	}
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

// sdesKeysForDiago drops the lifetime from each a=crypto key: diago
// base64-decodes everything after inline:, so `inline:KEY|2^31` fails it.
// An MKI stays: diago has none, so that call fails at setup rather than
// decrypting nothing.
func sdesKeysForDiago(audio []byte) []byte {
	return sdp.EditCryptos(audio, func(c *sdp.Crypto) { c.Lifetime = "" })
}

var _ rtpmux.Writer = (*rtpTransport)(nil)
