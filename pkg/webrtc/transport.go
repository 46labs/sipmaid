package webrtc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5/stdnet"
)

// Transport is one endpoint's WebRTC media leg: a UDP socket bound at
// creation so the SDP port is known before the offer, a pion/ice agent
// gathering host candidates on that socket, and the demux that turns the
// selected pair into diago's RTP and RTCP PacketConns.
type Transport struct {
	sock  *net.UDPConn
	mux   *ice.UDPMuxDefault
	agent *ice.Agent
	dm    *demux
	local Local

	state atomic.Int32 // ice.ConnectionState
}

const gatherTimeout = 5 * time.Second

// OnRTPWrite has f see each RTP datagram just before it goes out.
func (t *Transport) OnRTPWrite(f func(p []byte)) { t.dm.onRTPWrite.Store(&f) }

// New binds a UDP socket on bindIP and gathers host candidates. A nil or
// unspecified bindIP binds the wildcard and enumerates every interface
// (pion needs a Net for that). advertiseIP, when it differs from the bind
// address, replaces the candidate IP the way advertise_media replaces the
// SDP connection address.
func New(bindIP, advertiseIP net.IP) (t *Transport, err error) {
	t = &Transport{}
	defer func() {
		if err != nil {
			_ = t.Close()
		}
	}()

	wildcard := bindIP == nil || bindIP.IsUnspecified()
	laddr := &net.UDPAddr{IP: bindIP}
	if wildcard {
		laddr.IP = net.IPv4zero
	}
	t.sock, err = net.ListenUDP("udp4", laddr)
	if err != nil {
		return nil, fmt.Errorf("webrtc: bind media socket: %w", err)
	}
	t.dm = newDemux(t.sock.LocalAddr(), t.release)

	params := ice.UDPMuxParams{UDPConn: t.sock}
	if wildcard {
		n, nerr := stdnet.NewNet()
		if nerr != nil {
			return nil, fmt.Errorf("webrtc: stdnet: %w", nerr)
		}
		params.Net = n
	}
	t.mux = ice.NewUDPMuxDefault(params)

	if err := t.newAgent(bindIP, advertiseIP, wildcard); err != nil {
		return nil, err
	}
	cands, err := t.gather()
	if err != nil {
		return nil, err
	}
	ufrag, pwd, err := t.agent.GetLocalUserCredentials()
	if err != nil {
		return nil, err
	}
	t.local = Local{Ufrag: ufrag, Pwd: pwd, Candidates: cands}
	return t, nil
}

// newAgent builds the host-only ICE agent over the mux and wires its
// connection state into t.
func (t *Transport) newAgent(bindIP, advertiseIP net.IP, wildcard bool) error {
	opts := []ice.AgentOption{
		ice.WithUDPMux(t.mux),
		ice.WithNetworkTypes([]ice.NetworkType{ice.NetworkTypeUDP4}),
		ice.WithCandidateTypes([]ice.CandidateType{ice.CandidateTypeHost}),
	}
	// pion skips loopback host candidates unless asked; the compose DUT and
	// the loopback tests live on 127.0.0.1.
	if wildcard || bindIP.IsLoopback() {
		opts = append(opts, ice.WithIncludeLoopback())
	}
	// advertise_media replaces the candidate address, on a wildcard bind
	// as well: every enumerated interface then maps to the one external
	// address, and the duplicates are dropped by gather.
	if advertiseIP != nil && !advertiseIP.IsUnspecified() && !advertiseIP.Equal(bindIP) {
		opts = append(opts, ice.WithAddressRewriteRules(ice.AddressRewriteRule{External: []string{advertiseIP.String()}}))
	}
	agent, err := ice.NewAgentWithOptions(opts...)
	if err != nil {
		return fmt.Errorf("webrtc: ice agent: %w", err)
	}
	t.agent = agent
	return t.agent.OnConnectionStateChange(func(s ice.ConnectionState) {
		t.state.Store(int32(s))
	})
}

// gather runs candidate gathering to completion and returns the distinct
// host candidates, marshalled for the SDP.
func (t *Transport) gather() ([]string, error) {
	done := make(chan struct{})
	var cands []string
	seen := map[string]bool{}
	if err := t.agent.OnCandidate(func(c ice.Candidate) {
		if c == nil {
			close(done)
			return
		}
		if key := c.Address() + ":" + strconv.Itoa(c.Port()); !seen[key] {
			seen[key] = true
			cands = append(cands, c.Marshal())
		}
	}); err != nil {
		return nil, err
	}
	if err := t.agent.GatherCandidates(); err != nil {
		return nil, fmt.Errorf("webrtc: gather candidates: %w", err)
	}
	select {
	case <-done:
	case <-time.After(gatherTimeout):
		return nil, errors.New("webrtc: ICE gathering did not complete")
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("webrtc: no host candidate on %s", t.sock.LocalAddr())
	}
	return cands, nil
}

// Local returns the ICE credentials and candidates for the SDP.
func (t *Transport) Local() Local { return t.local }

// Port is the UDP port the socket bound: the SDP m= port and the
// candidate port.
func (t *Transport) Port() int {
	return t.sock.LocalAddr().(*net.UDPAddr).Port
}

// RTP and RTCP are the PacketConns to hand diago's InitWithListeners. They
// exist from New and block on read until ICE connects.
func (t *Transport) RTP() net.PacketConn  { return t.dm.pair.RTP() }
func (t *Transport) RTCP() net.PacketConn { return t.dm.pair.RTCP() }

// Connect installs the peer's candidates and starts connectivity checks:
// controlling when this endpoint sent the offer, controlled when it
// answered. It returns at once; AwaitConnect waits for the pair.
func (t *Transport) Connect(r Remote, controlling bool) error {
	added := 0
	for _, raw := range r.Candidates {
		cand, err := ice.UnmarshalCandidate(raw)
		if err != nil {
			return fmt.Errorf("webrtc: remote candidate %q: %w", raw, err)
		}
		if cand.NetworkType() != ice.NetworkTypeUDP4 {
			continue
		}
		if err := t.agent.AddRemoteCandidate(cand); err != nil {
			return fmt.Errorf("webrtc: add remote candidate: %w", err)
		}
		added++
	}
	if added == 0 {
		return errors.New("webrtc: remote offered no UDP IPv4 candidate")
	}
	var conn *ice.Conn
	var err error
	if controlling {
		conn, err = t.agent.StartDial(r.Ufrag, r.Pwd)
	} else {
		conn, err = t.agent.StartAccept(r.Ufrag, r.Pwd)
	}
	if err != nil {
		return fmt.Errorf("webrtc: start ICE: %w", err)
	}
	t.dm.attach(conn)
	return nil
}

// AwaitConnect blocks until a pair is selected or ctx ends. pion signals
// the selected pair before its state callback runs, so the state is
// settled here as well; a later Disconnected or Failed still overrides it.
func (t *Transport) AwaitConnect(ctx context.Context) error {
	if err := t.agent.AwaitConnect(ctx); err != nil {
		return fmt.Errorf("webrtc: ICE: %w", err)
	}
	for {
		old := t.state.Load()
		switch ice.ConnectionState(old) {
		case ice.ConnectionStateUnknown, ice.ConnectionStateNew, ice.ConnectionStateChecking:
			if t.state.CompareAndSwap(old, int32(ice.ConnectionStateConnected)) {
				return nil
			}
		default:
			return nil
		}
	}
}

// RTCPCount is the RTCP received over the selected pair, on the RTP port.
func (t *Transport) RTCPCount() int64 { return t.dm.rtcp.Load() }

// Connected reports whether ICE has a selected pair.
func (t *Transport) Connected() bool {
	switch ice.ConnectionState(t.state.Load()) {
	case ice.ConnectionStateConnected, ice.ConnectionStateCompleted:
		return true
	}
	return false
}

// State is the agent's connection state name, for reports.
func (t *Transport) State() string {
	return ice.ConnectionState(t.state.Load()).String()
}

// Close releases everything once. diago's MediaSession.Close closes both
// PacketConns, which lands here too, so repeats are no-ops.
func (t *Transport) Close() error {
	if t.dm != nil {
		return t.dm.Close()
	}
	t.release()
	return nil
}

func (t *Transport) release() {
	if t.agent != nil {
		_ = t.agent.Close()
	}
	if t.mux != nil {
		_ = t.mux.Close()
	}
	if t.sock != nil {
		_ = t.sock.Close()
	}
}

// LastRTPArrival is when the RTP datagram diago last read arrived at the
// demux; zero before the first.
func (t *Transport) LastRTPArrival() time.Time { return t.dm.pair.LastRTPArrival() }
