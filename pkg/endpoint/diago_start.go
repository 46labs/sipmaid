package endpoint

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/gobwas/ws"
	"github.com/pion/srtp/v3"
	"golang.org/x/sync/singleflight"

	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/types"
)

// observeMessage is registered on the TransportLayer; it sees every
// inbound message synchronously in the UDP read goroutine, before
// sipgo's TransactionLayer spawns its per-response goroutine. We use
// this to receive INVITE responses in strict wire order regardless of
// the client-TX FSM state (which would otherwise drop 1xx after 2xx).
//
// Keyed by the request's Via branch ID (which sendRequest stamped
// before calling TransactionRequest). Sends are non-blocking — the
// per-tx channel is buffered, but if a runaway scenario fills it we
// log and drop. Sends to an unregistered branch are ignored: any
// response not from a tx we created is irrelevant.
func (d *Diago) observeMessage(msg sip.Message) {
	if req, ok := msg.(*sip.Request); ok {
		d.countArrival(req)
		return
	}
	res, ok := msg.(*sip.Response)
	if !ok {
		return
	}
	// Skip CANCEL responses. CANCEL reuses the INVITE's top Via branch
	// per RFC 3261 §17.1.1.3, so a CSeq-blind route-by-branch would
	// mis-deliver the 200 OK to CANCEL into the INVITE observer — the
	// INVITE response handler would then run captureDialogState and
	// fire EventAnswered on a dialog that's actually being torn down,
	// transitioning to PhaseAnswering / PhaseAnswered. Filter on CSeq
	// method so CANCEL responses flow through sipgo's own tx.Responses()
	// instead, where sendCancel already drains them. All other request
	// methods (INVITE, BYE, re-INVITE, INFO, …) use their own distinct
	// Via branches and don't have this conflict.
	if cseqMethodFromResponse(res) == string(sip.CANCEL) {
		return
	}
	via := res.Via()
	if via == nil {
		return
	}
	branchID, _ := via.Params.Get("branch")
	if branchID == "" {
		return
	}
	d.txObserversMu.Lock()
	ch := d.txObservers[branchID]
	d.txObserversMu.Unlock()
	if ch == nil {
		return
	}
	if !trySend(ch, res) {
		log.Printf("diago %q: response observer channel full for branch %s; dropping status %d", d.name, branchID, res.StatusCode)
	}
}

// transport is the participant's SIP transport in lower case, udp without
// one.
func (d *Diago) transport() string {
	if d.cfg.Transport == "" {
		return types.TransportUDP
	}
	return strings.ToLower(d.cfg.Transport)
}

func (d *Diago) isWebSocket() bool {
	return isWebSocketTransport(d.transport())
}

// Start initializes the SIP endpoint: creates UserAgent, Client, Server,
// registers SIP request handlers, and starts listening.
func (d *Diago) Start(ctx context.Context, cfg types.Participant) error {
	d.cfg = cfg
	d.currentCall.pendingTx = make(map[string][]pendingTransaction)
	// A fresh owner: a Stop before this Start ended the last one, and one a
	// pre-Start SetCapture ran ends here rather than leaking.
	d.currentCall.media.stop(func() {})
	d.currentCall.media = &mediaOwner{}
	d.currentCall.pendingInvites = make(map[*dialog.State][]*sip.Request)
	d.currentCall.inviteAckRouting = make(map[inviteAckKey]*dialog.State)
	d.currentCall.dialogs = dialog.NewManager()
	d.currentCall.dialogs.Set("default") // Call-ID and CSeq=1 set by dialog.NewState.

	if err := d.loadSTIRConfig(cfg); err != nil {
		return fmt.Errorf("diago %q: STIR config: %w", d.name, err)
	}

	host, portStr, err := net.SplitHostPort(cfg.Bind)
	if err != nil {
		return fmt.Errorf("diago %q: invalid bind address %q: %w", d.name, cfg.Bind, err)
	}
	portInt, err := strconv.Atoi(portStr)
	if err != nil {
		return fmt.Errorf("diago %q: invalid port %q: %w", d.name, portStr, err)
	}
	// Range-check here: an out-of-range port reaches ListenAndServe, whose
	// failure surfaces five seconds later as "timeout waiting for server to
	// start" and says nothing about the port.
	if portInt < 0 || portInt > 65535 {
		return fmt.Errorf("diago %q: bind port %d out of range", d.name, portInt)
	}

	// Resolve the advertised addresses once. An endpoint behind 1:1 NAT (an
	// EC2 Elastic IP) cannot bind its public address, so what it binds and
	// what it must put on the wire are different addresses; with no
	// advertise_* attributes both collapse to the bind address.
	if err := d.resolveAdvertised(cfg, host, portInt); err != nil {
		return err
	}

	// Create MediaSession for RTP/RTCP with OS-allocated port.
	//
	// Assigned via a local, NOT straight into the field: diago returns a
	// non-nil half-built session alongside its error, and its Close() then
	// dereferences the socket it never opened. Stop() guards on `mediaSess !=
	// nil`, so storing the failed value turns a bind error into a panic — and
	// a bind error is a routine outcome here, not a corner case (two overlapping
	// hostNetwork runs collide on the fixed node ports by design).
	// An empty bind host (":5060") means the wildcard, the same as
	// "0.0.0.0:5060" — but net.ParseIP("") is nil and diago rejects a nil
	// local address, so the two spellings of one intent behaved differently.
	d.mediaIP = bindMediaIP(host)
	var ms *media.MediaSession
	switch {
	case strings.EqualFold(cfg.Media, "webrtc"):
		// Browser-style media: ICE over one UDP socket, DTLS-SRTP keyed by
		// diago, RTP and RTCP multiplexed. The MediaSession rides the ICE
		// transport's conns instead of sockets of its own.
		mediaSess, leg, err := d.newWebRTCMediaSession(d.mediaIP, d.advMediaIP)
		if err != nil {
			return fmt.Errorf("diago %q: create webrtc media session: %w", d.name, err)
		}
		ms = mediaSess
		d.currentCall.webrtc = leg
	case cfg.ICE:
		// Plain RTP over ICE: the session rides the ICE transport's conns,
		// RTP and RTCP multiplexed on the selected pair.
		mediaSess, leg, err := d.newICEMediaSession(d.mediaIP, d.advMediaIP)
		if err != nil {
			return fmt.Errorf("diago %q: create ICE media session: %w", d.name, err)
		}
		ms = mediaSess
		d.currentCall.webrtc = leg
	default:
		mediaSess, mux, err := d.newPlainMediaSession()
		if err != nil {
			return fmt.Errorf("diago %q: create media session: %w", d.name, err)
		}
		d.currentCall.wire = mux
		// The socket bound the bind IP above; the SDP must carry the advertised
		// one. ExternalIP drives the c= line (diago media_session.go); the o=
		// line is rewritten in advertiseSDPOrigin on the way out.
		mediaSess.ExternalIP = d.advMediaIP
		ms = mediaSess
	}

	// codec= narrows the offer; the default list stays diago's.
	if codecs, cerr := codecsFor(cfg.Codec); cerr != nil {
		// Not published yet, so Stop cannot reach it.
		_ = ms.Close()
		return fmt.Errorf("diago %q: %w", d.name, cerr)
	} else if codecs != nil {
		ms.Codecs = codecs
	}

	// Configure SDES-SRTP if requested.
	if cfg.SRTP == "sdes" {
		ms.SecureRTP = 1
		ms.SRTPAlg = uint16(d.sdesProfile())
	}
	d.currentCall.setMediaSession(ms)

	// Determine transport early (needed for TLS config on UA).
	transport := d.transport()

	if err := d.newUA(cfg, transport); err != nil {
		return err
	}

	// Create Server before Client. ListenAndServe (below) binds the UDP socket
	// and registers it in the transport connection pool. When the Client is
	// created with WithClientConnectionAddr, it finds the existing connection
	// in the pool and reuses it instead of binding a second socket.
	d.server, err = sipgo.NewServer(d.ua)
	if err != nil {
		return fmt.Errorf("diago %q: create server: %w", d.name, err)
	}

	blockingHandler := func(req *sip.Request, tx sip.ServerTransaction) { d.handleRequest(ctx, req, tx) }
	// INVITE — no auto-100. The test must explicitly send 100 Trying.
	d.server.OnInvite(blockingHandler)
	d.server.OnAck(d.handleAck)
	d.server.OnBye(blockingHandler)
	d.server.OnCancel(blockingHandler)
	d.server.OnOptions(blockingHandler)
	d.server.OnRegister(blockingHandler)
	d.server.OnInfo(blockingHandler)
	d.server.OnMessage(blockingHandler)
	d.server.OnNotify(blockingHandler)
	d.server.OnRefer(blockingHandler)
	d.server.OnSubscribe(blockingHandler)
	d.server.OnUpdate(blockingHandler)
	d.server.OnPrack(blockingHandler)

	poolAddr, err := d.listen(ctx, cfg, transport)
	if err != nil {
		return err
	}
	return d.newClient(host, transport, poolAddr)
}

// tlsConfigs builds a secure transport's outbound and inbound TLS configs.
// The outbound one records the handshake this endpoint dialed, the inbound
// one each accepted connection's under its peer address.
func (d *Diago) tlsConfigs(cfg types.Participant) (*tls.Config, *tls.Config, error) {
	// Outbound config — used by the SIP client when this endpoint dials
	// a remote TLS peer. Its VerifyConnection writes to lastSentTLSState
	// because, semantically, this is the handshake "we sent" the
	// connection toward.
	//
	// Mutual TLS (client presenting a cert to the server) is not in
	// scope for current sipmaid scenarios — outboundCfg.Certificates is
	// intentionally empty. Add it here if a future scenario needs mTLS.
	outboundCfg := &tls.Config{}
	if cfg.TLSInsecure {
		outboundCfg.InsecureSkipVerify = true
	}
	if cfg.TLSServerName != "" {
		outboundCfg.ServerName = cfg.TLSServerName
	}
	outboundCfg.VerifyConnection = func(state tls.ConnectionState) error {
		cp := state
		d.mu.Lock()
		d.lastSentTLSState = &cp
		d.mu.Unlock()
		return nil
	}

	// Every TLS endpoint accepts too: a UAC's bind port receives
	// in-dialog requests.
	cert, err := generateSelfSignedCert(d.advHost)
	if err != nil {
		return nil, nil, fmt.Errorf("diago %q: generate self-signed cert: %w", d.name, err)
	}
	inboundCfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		// Ask, not require: @assert.tls.cert_* reads a client's
		// certificate, and a peer without one still connects.
		ClientAuth: tls.RequestClientCert,
	}
	// Each accepted connection records its handshake under the peer
	// address its messages carry as Source.
	d.acceptedTLS = map[string]*tls.ConnectionState{}
	inboundCfg.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		peer := hello.Conn.RemoteAddr().String()
		cfg := inboundCfg.Clone()
		cfg.GetConfigForClient = nil
		cfg.VerifyConnection = func(state tls.ConnectionState) error {
			cp := state
			d.mu.Lock()
			d.acceptedTLS[peer] = &cp
			d.mu.Unlock()
			return nil
		}
		return cfg, nil
	}
	return outboundCfg, inboundCfg, nil
}

// newUA creates the user agent and registers the pre-FSM response observer.
func (d *Diago) newUA(cfg types.Participant, transport string) error {
	uaOpts := []sipgo.UserAgentOption{sipgo.WithUserAgentHostname(d.advHost)}
	if isSecureTransport(transport) {
		outboundCfg, inboundCfg, err := d.tlsConfigs(cfg)
		if err != nil {
			return err
		}
		d.inboundTLSConfig = inboundCfg
		// sipgo dials only when no pooled connection to the address is
		// open, so a dial supersedes any accepted handshake from it.
		dialer := func(laddr net.Addr) net.Dialer {
			return net.Dialer{Timeout: time.Minute, LocalAddr: laddr, ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
				d.mu.Lock()
				delete(d.acceptedTLS, address)
				d.mu.Unlock()
				return nil
			}}
		}
		uaOpts = append(uaOpts,
			sipgo.WithUserAgenTLSConfig(outboundCfg),
			sipgo.WithUserAgentTransportLayerOptions(sip.WithTransportLayerTransports(sip.TransportsConfig{
				TLS: &sip.TransportTLS{TransportTCP: &sip.TransportTCP{DialerCreate: dialer}},
			})))
	}
	var err error
	d.ua, err = newUserAgent(transport, cfg.Origin, uaOpts...)
	if err != nil {
		return fmt.Errorf("diago %q: create UA: %w", d.name, err)
	}
	// Pre-FSM response observer: sipgo's client TX FSM silently drops 1xx
	// that arrive after a 2xx has moved it to Accepted
	// (transaction_client_tx_fsm.go, the default arm). Forking peers emit multiple early-dialog responses
	// in rapid succession; this observer captures them at the transport
	// layer (before TX matching) and routes them via per-branch channels
	// consumed by sendRequest's response goroutine.
	d.ua.TransportLayer().OnMessage(d.observeMessage)
	return nil
}

// listen starts the SIP listener on cfg.Bind, waits for it to be up and for
// sipgo's transport pool to hold it, and returns the address the pool
// registered it under. An ephemeral bind port becomes the advertised port.
func (d *Diago) listen(ctx context.Context, cfg types.Participant, transport string) (string, error) {
	// Start listening in a goroutine. Use a ready channel to know when the
	// listener is up before returning.
	srvCtx, cancel := context.WithCancel(ctx)
	d.cancel = cancel
	d.ctx = srvCtx
	d.listenDone = make(chan struct{})

	// listenAddr captures the address the listener reported, which is the key
	// sipgo's transport pool registers it under. It is NOT always cfg.Bind: a
	// wildcard bind opens a dual-stack socket whose local address reads
	// "[::]:port", so a pool lookup on the literal "0.0.0.0:port" never
	// matches. Written by the ready callback (sipgo's goroutine), read after
	// listenReady closes.
	listenReady := make(chan struct{})
	var listenAddr atomic.Pointer[string]
	srvCtx = context.WithValue(srvCtx, sipgo.ListenReadyCtxKey, //nolint:staticcheck // sipgo defines key as string
		sipgo.ListenReadyFuncCtxValue(func(network string, addr string) {
			select {
			case <-listenReady:
			default:
				listenAddr.Store(&addr)
				close(listenReady)
			}
		}),
	)

	// Every endpoint listens, whichever role it plays: in SIP a "UAC" still
	// receives in-dialog requests (BYE, re-INVITE) on its bind port.
	go d.serve(srvCtx, transport, cfg.Bind)

	// Wait for the server to be ready, to fail, or the context to be cancelled.
	select {
	case <-listenReady:
	case <-d.listenDone:
		cancel()
		return "", fmt.Errorf("diago %q: %s listener: %w", d.name, transport, d.listenErr)
	case <-time.After(5 * time.Second):
		cancel()
		return "", fmt.Errorf("diago %q: timeout waiting for server to start", d.name)
	case <-ctx.Done():
		cancel()
		return "", ctx.Err()
	}

	// sipgo race: listenReadyCtx fires AFTER net.ListenUDP succeeds
	// but BEFORE srv.tp.ServeUDP() calls pool.Add() (sipgo
	// server.go, transport_udp.go). If the client (created
	// below) opens TransactionRequest before pool.Add() runs,
	// sipgo's createConnection misses the pool and ListenPackets on
	// the same laddr → kernel EADDRINUSE. Wait deterministically by
	// polling TransportLayer().GetConnection until the listener
	// appears in the pool; yield the scheduler between attempts so
	// the ServeUDP goroutine gets to run.
	poolAddr := cfg.Bind
	if a := listenAddr.Load(); a != nil && *a != "" {
		poolAddr = *a
	}

	// An ephemeral bind ("host:0", which run.go defaults benchmark endpoints
	// to) leaves advPort at 0, and sipgo omits a zero port when it serializes
	// a URI or Via (uri.go, headers.go). The peer then reads the
	// absent port as 5060 and addresses its responses and in-dialog requests
	// there. Adopt the port the listener actually got. Only when no port is
	// known yet: an explicit advertise_sip port, or a fixed bind port, is
	// already in advPort and must win.
	if d.advPort == 0 {
		if _, portStr, perr := net.SplitHostPort(poolAddr); perr == nil {
			if port, cerr := strconv.Atoi(portStr); cerr == nil {
				d.advPort = port
			}
		}
	}
	// Only the UDP and TCP listeners register themselves in the pool. The TLS
	// and WebSocket transports add entries on Accept (sipgo transport_ws.go
	// initConnection), so an endpoint that has accepted nothing would wait
	// out the deadline and fail Start.
	if !isSecureTransport(transport) && !isWebSocketTransport(transport) {
		waitDeadline := time.Now().Add(2 * time.Second)
		for {
			if _, gerr := d.server.TransportLayer().GetConnection(transport, poolAddr); gerr == nil {
				break
			}
			if time.Now().After(waitDeadline) {
				cancel()
				return "", fmt.Errorf("diago %q: timeout waiting for transport pool to register listener", d.name)
			}
			runtime.Gosched()
		}
	}
	return poolAddr, nil
}

// newClient creates the client this endpoint sends from, bound to the
// listener's address, or for TLS and WebSocket to an ephemeral port of host.
func (d *Diago) newClient(host, transport, poolAddr string) error {
	// Create Client bound to the correct source IP.
	//
	// For TLS, two ports are at play:
	// - The transport SOCKET source port (WithClientConnectionAddr) must be
	//   ephemeral because cfg.Bind is owned by the TLS listener; binding the
	//   same port for outbound would conflict.
	// - The SIP Via/Contact port advertised to peers (WithClientPort(portInt))
	//   stays at cfg.Bind so the peer knows where to reach this endpoint for
	//   in-dialog requests (BYE, re-INVITE). The DUT uses the 'n' flag
	//   (ignore port) for TLS trunk identification.
	clientAddr := poolAddr
	if isSecureTransport(transport) || isWebSocketTransport(transport) {
		clientAddr = host + ":0"
	}
	clientOpts := []sipgo.ClientOption{
		sipgo.WithClientHostname(d.advHost),
		sipgo.WithClientPort(d.advPort),
		sipgo.WithClientConnectionAddr(clientAddr),
	}
	if transport == types.TransportWSS {
		// The wss client sets each request's local address itself (see
		// pinTransport), which sipgo's connection address option would
		// overwrite. The first request dials from host with an ephemeral
		// port, the rest name the live WebSocket's own address.
		clientOpts = clientOpts[:2]
		d.wssLaddr = sip.Addr{IP: net.ParseIP(host), Hostname: host}
	}
	var err error
	d.client, err = sipgo.NewClient(d.ua, clientOpts...)
	if err != nil {
		d.cancel()
		return fmt.Errorf("diago %q: create client: %w", d.name, err)
	}
	return nil
}

// certCache memoizes self-signed certs per host, which their SubjectAltName
// holds: RSA-2048 costs about 50 ms a cert, and a benchmark starts many
// endpoints on one host. RSA, not ECDSA, keeps the opensips DUT's wolfSSL
// working. singleflight makes one generation per host. Nothing expires: a
// cert lives 24 h, so a process running past that fails inbound TLS until
// it restarts.
var (
	certCache      sync.Map // host -> tls.Certificate
	certCacheGroup singleflight.Group
)

// isSecureTransport reports whether the transport runs over TLS: tls, or wss
// (SIP over secure WebSocket, RFC 7118).
func isSecureTransport(transport string) bool {
	return transport == types.TransportTLS || transport == types.TransportWSS
}

// serve runs the SIP listener for the transport until ctx ends, then records
// its error and closes listenDone. TLS and wss listeners take the inbound TLS config; sipgo names
// the wss listener "ws" plus that config.
func (d *Diago) serve(ctx context.Context, transport, bind string) {
	defer close(d.listenDone)
	var err error
	switch {
	case transport == types.TransportWSS:
		err = d.server.ListenAndServeTLS(ctx, types.TransportWS, bind, d.inboundTLSConfig)
	case isSecureTransport(transport):
		err = d.server.ListenAndServeTLS(ctx, types.TransportTCP, bind, d.inboundTLSConfig)
	case transport == types.TransportUDP:
		err = d.serveUDP(ctx, bind)
	default:
		err = d.server.ListenAndServe(ctx, transport, bind)
	}
	if err != nil && ctx.Err() == nil {
		log.Printf("diago %q: %s listener: %v", d.name, transport, err)
	}
	d.listenErr = err
}

// serveUDP is sipgo's UDP ListenAndServe, returning only once the socket is
// closed: sipgo closes it from a goroutine nothing waits for, so the next
// endpoint on the port could still find it bound. The one Close of a conn
// returns after the kernel releases the socket.
func (d *Diago) serveUDP(ctx context.Context, bind string) error {
	laddr, err := net.ResolveUDPAddr("udp", bind)
	if err != nil {
		return fmt.Errorf("fail to resolve address. err=%w", err)
	}
	conn, err := net.ListenUDP("udp", laddr)
	if err != nil {
		return fmt.Errorf("listen udp error. err=%w", err)
	}
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = conn.Close(); close(closed) })
	if ready, ok := ctx.Value(sipgo.ListenReadyCtxKey).(sipgo.ListenReadyFuncCtxValue); ok {
		ready("udp", conn.LocalAddr().String())
	}
	err = d.server.ServeUDP(conn)
	if stop() {
		_ = conn.Close()
	} else {
		<-closed
	}
	return err
}

// newPlainMediaSession builds a plain RTP session, muxed for rtcp_mux=true.
// Its sockets are always sipmaid's: the transport stamps each datagram on
// arrival, which the receive pump needs (rtp_inbox.go).
func (d *Diago) newPlainMediaSession() (*media.MediaSession, *rtpTransport, error) {
	var profile srtp.ProtectionProfile
	if d.cfg.SRTP == "sdes" {
		profile = d.sdesProfile()
	}
	cfg := transportConfig{mux: d.cfg.RTCPMux, silent: strings.EqualFold(d.cfg.RTCP, "off"), track: d.trackRTP.Load(), profile: profile}
	if d.mediaIP == nil {
		return nil, nil, errors.New("media session: local addr must be set") // as NewMediaSession
	}
	m, err := newRTPTransport(d.mediaIP, cfg)
	if err != nil {
		return nil, nil, err
	}
	return listenerSession(m.pair.RTP(), m.pair.RTCP()), m, nil
}

// listenerSession is NewMediaSession's session over caller-owned conns.
// InitWithListeners takes Laddr from the RTCP conn; RemoteSDP sets Raddr.
func listenerSession(rtpConn, rtcpConn net.PacketConn) *media.MediaSession {
	sess := &media.MediaSession{
		Codecs: []media.Codec{media.CodecAudioUlaw, media.CodecAudioAlaw, media.CodecTelephoneEvent8000},
		Mode:   "sendrecv",
	}
	sess.InitWithListeners(rtpConn, rtcpConn, &net.UDPAddr{})
	return sess
}

// isWebSocketTransport reports whether the transport is ws or wss.
func isWebSocketTransport(transport string) bool {
	return transport == types.TransportWS || transport == types.TransportWSS
}

// wsDialerMu serialises every sipgo.NewUA call, because the WebSocket
// transports take a copy of the package value ws.DefaultDialer inside it.
var wsDialerMu sync.Mutex

// newUserAgent builds the sipgo UA. On wss with an Origin, the HTTP Origin
// header rides on ws.DefaultDialer for the duration of the call: sipgo's
// TransportWS.init copies that value by struct (transport_ws.go), the wss
// dial upgrades with the copy, and no public hook reaches the copy. The value
// is restored before the mutex is released, so endpoints with other origins
// cannot cross.
func newUserAgent(transport, origin string, opts ...sipgo.UserAgentOption) (*sipgo.UserAgent, error) {
	wsDialerMu.Lock()
	defer wsDialerMu.Unlock()
	if transport == types.TransportWSS && origin != "" {
		prev := ws.DefaultDialer.Header
		ws.DefaultDialer.Header = ws.HandshakeHeaderHTTP(http.Header{"Origin": {origin}})
		defer func() { ws.DefaultDialer.Header = prev }()
	}
	return sipgo.NewUA(opts...)
}

// pinTransport fixes the wire transport of an outbound request on a
// WebSocket endpoint. sipgo derives it from the R-URI or Route transport
// parameter when one is present (sip/request.go), and RFC 7118 puts
// transport=ws in Contact and Record-Route for wss as well, so an in-dialog
// request would otherwise leave over plain ws.
func (d *Diago) pinTransport(req *sip.Request) {
	t := d.transport()
	if !isWebSocketTransport(t) {
		return
	}
	req.SetTransport(strings.ToUpper(t))
	if t == types.TransportWSS {
		req.Laddr = d.wssRequestLaddr()
	}
}

// wssRequestLaddr returns the local address the next wss request should
// claim, so that it rides the WebSocket the endpoint already holds.
//
// sipgo (through v1.6.0) keys the WSS pool by the local address:
// transport_wss.go passes laddr where addSingleflight expects raddr, so a
// request with an ephemeral local port never finds the connection the
// previous one opened and every request dials a new WebSocket. Behind a load
// balancer those dials land on different replicas, and digest nonces, the
// registration binding and in-dialog routing all break. The pool does hold
// the connection under its own local address as well, and sipgo looks a
// request up by its local address when that carries a port, so naming the
// live connection's address reuses it. When no connection is live (none yet,
// or the peer closed it and sipgo dropped it) the address goes back to
// host:0 and the next request dials afresh from an ephemeral port.
func (d *Diago) wssRequestLaddr() sip.Addr {
	d.mu.Lock()
	defer d.mu.Unlock()
	tl := d.client.TransportLayer()
	// lookup returns the pooled connection under key and gives back the
	// reference the lookup took: the pool's own reference keeps the socket.
	lookup := func(key string) sip.Connection {
		if key == "" {
			return nil
		}
		conn, err := tl.GetConnection(types.TransportWSS, key)
		if err != nil || conn == nil {
			return nil
		}
		_, _ = conn.TryClose()
		return conn
	}
	candidates := []string{d.wssConnKey}
	// The host:0 alias outlives a close (sipgo removes a connection's own
	// keys only), so a connection found through it counts only while its
	// own local-address key is still in the pool.
	if conn := lookup(d.wssLaddr.String()); conn != nil {
		candidates = append(candidates, conn.LocalAddr().String())
	}
	for _, key := range candidates {
		conn := lookup(key)
		if conn == nil {
			continue
		}
		if a, ok := conn.LocalAddr().(*net.TCPAddr); ok {
			d.wssConnKey = a.String()
			return sip.Addr{IP: a.IP, Port: a.Port, Hostname: a.IP.String()}
		}
	}
	d.wssConnKey = ""
	return d.wssLaddr
}

func generateSelfSignedCert(host string) (tls.Certificate, error) {
	if v, ok := certCache.Load(host); ok {
		return v.(tls.Certificate), nil
	}
	v, err, _ := certCacheGroup.Do(host, func() (any, error) {
		if v, ok := certCache.Load(host); ok {
			return v, nil
		}
		cert, err := newSelfSignedCert(host)
		if err != nil {
			return nil, err
		}
		certCache.Store(host, cert)
		return cert, nil
	})
	if err != nil {
		return tls.Certificate{}, err
	}
	return v.(tls.Certificate), nil
}

// newSelfSignedCert is the uncached cert factory. Use generateSelfSignedCert
// for normal endpoint setup; this exists for tests that need a fresh cert
// uncoupled from the process cache.
func newSelfSignedCert(host string) (tls.Certificate, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return tls.Certificate{}, err
	}

	// Random 128-bit serial — RFC 5280 §4.1.2.2 requires unique serial per
	// issuer, and these self-signed certs share their issuer (themselves).
	// Using a constant SerialNumber=1 confused TLS clients that cache by
	// (issuer, serial); randomizing fixes that. rand.Int returns [0, max),
	// so generate in [0, 2^128-1) and add 1 to guarantee a positive serial
	// (RFC 5280 §4.1.2.2 says serial MUST be positive).
	serialMax := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))
	serialMinusOne, err := rand.Int(rand.Reader, serialMax)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial := new(big.Int).Add(serialMinusOne, big.NewInt(1))

	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		NotBefore:             time.Now(),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}

	certDER, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}

	return tls.Certificate{
		Certificate: [][]byte{certDER},
		PrivateKey:  key,
	}, nil
}
