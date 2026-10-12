# WSS and WebRTC

A sipmaid participant acts as a browser: SIP over secure WebSocket, digest
credentials, and WebRTC media (ICE, DTLS-SRTP, rtcp-mux). Verified against the
compose DUT (opensips + rtpengine) and PEE (opensips + mediabridge +
FreeSWITCH).

## Goal

```
%% @participant.UAC bind=127.0.0.1:15064 transport=wss tls_insecure=true origin=https://portal.test domain=sipmaid-dut auth_user=alice auth_pass=secret media=webrtc
%% @participant.DUT type=passthrough target=127.0.0.1:5063 transport=wss
%% @participant.UAS bind=127.0.0.1:15062 transport=udp
```

- `transport=wss` joins `udp|tcp|tls`. `ws` is accepted for completeness and
  gets no DUT coverage.
- `origin=` is the WebSocket `Origin` request header. PEE's `proto_wss` runs
  `require_origin=1` and refuses the upgrade without it.
- `domain=` is the From host, and on REGISTER the R-URI host and the To/From
  host. Default: the advertised SIP host, as today.
- `auth_user=` / `auth_pass=` are digest credentials. A challenge is a scripted
  step and the retry is a scripted step; the endpoint adds the credentials to
  the retry. Nothing is sent that the diagram does not show.
- `media=webrtc` is one switch: full ICE with host candidates, DTLS-SRTP,
  rtcp-mux, `UDP/TLS/RTP/SAVPF`, `a=mid` with BUNDLE. It is independent of
  the signaling transport, so it runs over UDP against rtpengine before WSS
  exists.
- `@assert.media <P> srtp=dtls` extends the `srtp=` property. `ice=connected`
  is a new property. `rtcp_mux_negotiated` is unchanged.

The existing media stack (stats, observer, SRTP checks, recording, DTMF,
comfort noise, pcap) is untouched. That is the reason for the media design
below.

## Constraints

- sipgo v1.3.0 has `ws` and `wss` transports (server `ListenAndServeTLS(ctx,
  "ws", ...)` becomes `wss`; client `TransportWSS.CreateConnection`). The WSS
  dial sends no `Origin` and offers no way to add one:
  `TransportWSS.CreateConnection` upgrades with the unexported `t.dialer`
  (`transport_wss.go`: `t.dialer.TLSClient(conn, hostname)`,
  `t.dialer.Upgrade(tlsConn, u)`), `TransportWS.init` resets that field to
  `ws.DefaultDialer` (`transport_ws.go:55`), and the public `DialerCreate`
  hook is dead on both paths: the plain `ws` dial calls the unexported
  method `t.dialerCreate` (`transport_ws.go:263`), not the field. Upstream
  `main` is the same (`transport_wss.go` fetched from GitHub). The reset is
  the way in: `ws.DefaultDialer` is a package variable (`gobwas/ws`
  `dialer.go:44`) with a `Header HandshakeHeader` field (`:88`), and `init`
  copies it by value at `sipgo.NewUA` time; see Signaling.
- diago v0.28.0 `media.MediaSession` has DTLS-SRTP (`SecureRTP == 2`,
  `DTLSConf`) and `InitWithListeners(rtp, rtcp net.PacketConn, raddr)`. It
  has no ICE and no rtcp-mux: RTCP is read from a second socket
  (`media_session.go:942`) and `a=rtcp-mux` is commented out in its SDP
  generator (`:1213`). `RemoteSDP` only constructs the DTLS conn
  (`dtls.Client` / `dtls.Server`, `:587-595`; `emiago/dtls` `createConn`
  does no I/O); the handshake and SRTP keying run in `onFinalize`
  (`:606-680`), called by `Finalize()` (`:686-692`). sipmaid never calls
  `Finalize` today.
  `InitWithListeners` sets `Mode` to sendrecv, derives `Laddr` from the RTCP
  conn's `LocalAddr`, and dereferences `raddr` (`:189-196`, `:287`).
- pion/ice v4.4.7: `Agent.Dial` / `Accept` block until a pair connects
  (`transport.go:55-91`); `Conn` implements `net.Conn` (`:126-301`); STUN is
  handled inside the agent and only non-STUN datagrams reach `Conn.Read`
  (`candidate_base.go:365-383`); `AgentConfig.UDPMux` lets the agent gather
  its host candidate on a caller-owned socket (`agent_config.go:210`,
  `udp_mux.go:78-97`).
- mediabridge (`fix/xdp-dtls-passthrough`) relays DTLS end to end and is
  ICE-lite toward the browser: it answers with `a=ice-ufrag`, `a=ice-pwd`,
  one `typ host` candidate per media, and answers STUN. It rejects an answer
  whose DTLS media has rtcp-mux on one leg only (`callmanager/setup.go`,
  `checkDTLSMuxSymmetry`). So the browser side must run full ICE and must
  mux.
- PEE's WSS ingress (`opensips-routes.cfg`, `WSS_REQINIT`, `WSS_IDENTIFY`,
  `WSS_REGISTER`) requires: `Via` transport `WSS`; R-URI host equal to the
  socket's advertised hostname on out-of-dialog requests; From host equal to
  the realm on INVITE; To and From user equal to the credential user and
  host equal to the realm on REGISTER; at most one `Proxy-Authorization` on
  INVITE and one `Authorization` on REGISTER; an SDP offer with
  `UDP/TLS/RTP/SAVPF` and `a=fingerprint`. Digest is MD5 with `qop=auth`.
- OpenSIPS 3.6: `proto_wss` needs `tls_mgm` and a TLS library module; it is
  both WSS server and client. The TLS-handshake fix `78b0f3d346` is past the
  3.6.9 tag; PEE pins `549bcf0a5c` (verified with the GitHub compare API:
  39 commits past `3.6.9`, 19 past `78b0f3d346`).
- RFC 7118: Via transport tokens `WS` and `WSS` (§5.1); URI parameter
  `transport=ws` for both (§5.2); subprotocol `sip` (§4.1).
- The runner's media contract is diago-typed: `RtpReader()`, `RtpWriter()`,
  `RTPSession().ReadStats()`, `SetRTPObserver`, `SetRTCPHandlers`
  (`runner.go:171,589,630`).
- sipgo v1.3.0 keys the WSS client pool on the wrong address:
  `TransportWSS.CreateConnection` calls `addSingleflight(laddr, raddr, ...)`
  (`transport_wss.go:53`) where TCP, TLS and WS pass `(raddr, laddr)`
  (`transport_tls.go:42`, `transport_ws.go:245`,
  `transport_connection_pool.go:53`). Seen at runtime against the compose
  DUT: one call opens one WSS connection per request (three TCP SYNs to the
  wss socket for INVITE, ACK and BYE) and sipgo warns `WS ref went negative`
  on close, as it does `TCP ref went negative` on the TLS path. The
  connections stay open until `Stop`, and the DUT routes
  in-dialog requests back over one of them, so scenarios pass against the
  single-instance compose DUT. Against PEE's two-replica zone behind a load
  balancer they do not: the challenged REGISTER's retry dialed a second
  connection, landed on the other replica, and met a nonce it never issued
  (TLS accepts for the two requests seen on both pods' logs). Still present
  in sipgo v1.6.0 (`transport_wss.go:57`). sipmaid works around it without
  touching sipgo: the pool also holds the connection under its own local
  address, and sipgo looks a request up by its local address when that
  carries a port (`transport_layer.go:411`), so the wss endpoint sets every
  request's `Laddr` to the live WebSocket's local address
  (`wssRequestLaddr`) and one WebSocket carries the endpoint, as a
  browser's does. With no live connection the address falls back to
  host:0 and the request dials afresh from an ephemeral port, so a peer
  close does not strand the endpoint on a dead address or a TIME_WAIT
  port. `TestDiagoWSSSingleConnection` counts one TLS accept across two
  REGISTERs; `TestDiagoWSSReconnectAfterPeerClose` counts two when the
  peer closes in between. Upstream PR as side work.
- diago v0.28.0 `rtpUnmarshalPayload` (`rtp_parse.go:52-55`) copies a new
  payload into a reused `Payload` slice when it fits and returns without
  re-slicing, so the slice keeps the previous packet's length: a 4-byte
  telephone-event read after 160-byte G.711 surfaces as 160 bytes, and
  the RFC 4733 shape check rejects it. Found with the DTMF scenario (48
  well-formed events on the wire, none detected). sipmaid hands every
  reused packet an empty payload slice before the read (`media.go`
  `startRecordRTP`, `rtp_observer.go`). Upstream PR as side work.
- sipgo `WSConnection.Write` (`transport_ws.go:408`, same on v1.6.0 and
  main) sends a frame as two unlocked writes, header then payload. sipgo
  ACKs a non-2xx on its transaction goroutine before passing the final
  up, while sipmaid forwards the final from its transport observer at
  once, so the runner's next request could land between the two writes.
  PEE's OpenSIPS read it as a frame with opcode 13 and dropped the socket
  (one `softphone-invite` failure in about twenty runs). sipmaid keeps an
  `inviteGate` per sent INVITE, opened by the `tx.Responses()` drain on
  the first final with its status. The scripted ACK step waits on it and
  the status, not the dialog state, decides whether an ACK is still owed,
  so a rejected re-INVITE on an established dialog does not duplicate
  sipgo's ACK. The gate is marked `observed` when the response path
  forwards a non-2xx final, and on WS/WSS every request, CANCEL and
  response write first waits for observed gates, so a cleanup BYE with no
  ACK step in between is ordered too. Unobserved finals never block. The
  registry is endpoint-wide because concurrent calls share one endpoint
  and its socket. On WS/WSS the drain terminates a rejected transaction so
  a retransmitted final cannot write a second ACK.
  `TestDiagoWSSAutomaticACKBeforeNextWrite` holds the gate through a 407, a 200, a 488 to a re-INVITE and a 488 with
  no ACK step, and proves each next write is parked after the peer read
  sipgo's ACK whole. Residual, closed only by a write lock inside sipgo:
  sipgo's server-side automatic writes (100 Trying, 487/200 on CANCEL,
  duplicate-request resend) and a final for one call landing between
  another call's wait and its write. Upstream PR as side work.
- Writes in this cycle: sipmaid only. Dependencies are plain module
  requirements, no `replace`. Five upstream PRs are filed as side work and
  nothing here waits on them: sipgo, so `DialerCreate` is honoured on the
  WS and WSS dials, the WSS pool key matches the other transports, and a
  WebSocket frame is one locked write; diago, so a fingerprint mismatch
  fails the DTLS handshake and a reused packet gets the new payload
  length. PEE scenarios are a later cycle in that repository.

## Design

### Signaling: `transport=wss`

`Diago.Start` gains a `wss` branch beside `tls`:

- Listener: `server.ListenAndServeTLS(ctx, "ws", cfg.Bind, inboundTLS)`. Every
  endpoint listens, as for TLS, because a UAC receives in-dialog requests.
- Client: no connection address option; each request's `Laddr` is set by
  `pinTransport` to the live WebSocket's local address, or host:0 when
  there is none (the pool-key defect under Constraints). The bind port
  belongs to the listener. The transport-pool wait after
  `listenReady` (`diago.go:1406-1418`) is skipped for `ws` and `wss` as it
  is for `tls`: the WS listener adds pool entries only on `Accept`
  (`transport_ws.go:120,156`), so a UAC that has accepted nothing would wait
  out the two seconds and fail `Start`.
- Via transport `WSS` comes from the existing `strings.ToUpper(cfg.Transport)`.
- Contact and the 2xx Contact get `;transport=ws` when the transport is `ws`
  or `wss`.
- Every outbound request on a `ws`/`wss` endpoint gets `req.SetTransport`
  before it is sent: sipgo takes the wire transport from the R-URI or Route
  `transport=` parameter when one is present (`sip/request.go:131-147`),
  and RFC 7118 puts `transport=ws` there for wss too, so an in-dialog
  request would otherwise leave over plain ws. Proven by the loopback test:
  without the pin the UAS's BYE fails to send.
- TLS: the same outbound and inbound `tls.Config` as the `tls` branch, so
  `lastSentTLSState` / `lastReceivedTLSState` are captured and
  `@assert.tls.*` works. The self-signed cert is generated as today.
- Origin: `TransportWS.init` does `t.dialer = ws.DefaultDialer`
  (`transport_ws.go:55`), a struct copy of a package variable, and
  `TransportWSS.init` then sets the TLS fields on that copy
  (`transport_wss.go:18-35`). `Start` therefore sets
  `ws.DefaultDialer.Header = ws.HandshakeHeaderHTTP{"Origin": {origin}}`
  immediately before `sipgo.NewUA` and restores the previous value after,
  under a package mutex, so concurrent `Start`s with different origins
  cannot cross. The copy is per UA, so the setting is per endpoint. The
  `wss` dial upgrades with that copy whether or not a local address is set
  (`transport_wss.go:106`, `d.Header` written at gobwas `dialer.go:320`).
  The plain `ws` dial does not: with a local address it builds a fresh
  `ws.Dialer` with no `Header` (`transport_ws.go:67-80`), and the client
  always binds `host:0`, so `origin=` is `wss` only. No sipgo change; the
  upstream PR that makes `DialerCreate` honoured replaces this when merged.
  A wire test asserts the upgrade request carries
  `Sec-WebSocket-Protocol: sip` and the configured `Origin`.
- In-dialog requests from the DUT arrive on the same socket (PEE and the
  compose DUT run `fix_nated_contact`) or on a new connection to the
  listener. sipgo registers a client-dialed WS connection in the pool and
  reads it with the layer handler, so both work.

Model and parser: `types.Participant` gains `Origin`, `Domain`, `AuthUser`,
`AuthPass`; `applyParticipantAttr` gains the `origin`, `domain`,
`auth_user`, `auth_pass` cases (the switch today ends at `parser.go:623`
and an unknown key is dropped without a warning). Validator: `transport`
is one of `udp|tcp|tls|ws|wss`; `origin=` requires `wss`;
`@assert.tls` accepts `wss` beside `tls`.

Benchmark: `BenchmarkRunner` builds endpoints through the same `Start`, so
`transport=wss` applies with no further change. Load behaviour of WSS is
measured, not designed, here.

### Digest credentials

The retry rule lives in `sendRequestOn`: when the dialog holds an unanswered
401 or 407 challenge for this method and credentials are set, compute
`Authorization` or `Proxy-Authorization` from the challenge with
`github.com/icholy/digest` (an indirect requirement through sipgo today,
`go.mod:30`; it becomes direct) and add it. The digest `uri` is the
request's R-URI as serialised on the wire. The dialog records the nonce it
answered, so each challenge is answered once: a further 401/407 leaves the
next scripted request without credentials, and the diagram shows what the
DUT does with it. An explicit `@header Authorization:` or
`@header Proxy-Authorization:` on the step wins and suppresses the computed
header, so a request never carries two. CSeq increments as on any request.
`sipgo.Client.DoDigestAuth` is not used: it resends the request itself,
which bypasses the step model and the message audit.

Dialog FSM: a 401/407 to an initial INVITE fires `EventChallenged`, which
returns the dialog from Dialing/Trying/Ringing/Early to Init on the side
that received it and on the side that sent it. Without it the parent
dialog took `EventErrorResponse` to Terminated (the first To-tag adopts
the parent, `manager.go` primary-tag adoption), the retry's `invite_sent`
and the 2xx's `answered` were invalid transitions, and a call that was
answered on the wire reported `terminated`: no cleanup BYE, phase gates
closed. The loopback test asserts `answered` on both sides after the retry.
The event also drops early-dialog identity a tagged 1xx captured before
the challenge (remote tag, remote target, route set, first-provisional
marker), or the retry would build as a re-INVITE; the loopback test sends
a tagged 180 before the 407 and asserts the retry carries no To-tag.
Answered nonces are keyed per method, and `qop=auth-int` hashes the
request body.

Steps:

```
UAC->>DUT: REGISTER
DUT-->>UAC: 401 Unauthorized
UAC->>DUT: REGISTER
DUT-->>UAC: 200 OK

UAC->>DUT: INVITE
DUT-->>UAC: 407 Proxy Authentication Required
UAC->>DUT: ACK
UAC->>DUT: INVITE
```

`domain` applies to every out-of-dialog request, not only REGISTER: R-URI,
From and To hosts are the domain with no port, and the wire destination is
the target. PEE's ingress requires the From host to equal the realm on
INVITE, and a browser addresses everything to its registrar domain, so a
domain-less INVITE shape would not pass the path these scenarios exist for.

REGISTER: R-URI `sip:<domain>` with no user; From and To
`sip:<auth_user>@<domain>`, overridable with `From-User` / `To-User`;
Contact as today (participant name at the advertised address); `Expires`
through `@header`. The wire destination stays `target`, set with
`req.SetDestination` the way host overrides already do
(`diago.go:4446-4458`), so a `domain` that does not resolve in DNS never
reaches the dialer. `domain` falls back to the advertised host, and
`auth_user` to the participant name, so REGISTER works without credentials
against a DUT that does not challenge.

### Media: `media=webrtc`

New package `pkg/webrtc`, three units:

1. `Transport`: binds one UDP socket on the media bind host at `Start` and
   hands it to a pion/ice v4 `Agent` through `UDPMux`, with `NetworkTypes:
   [UDP4]`, host candidates only, not lite. A wildcard bind sets
   `UDPMuxParams.Net` (pion `stdnet`) so the agent can enumerate addresses
   (`udp_mux.go:86-89`); `advertise_media` goes in `AgentConfig.NAT1To1IPs`
   with the host candidate type, which replaces the candidate IP the way
   `ExternalIP` replaces `c=` (`agent_config.go:154-172`). The socket's
   port is therefore known before the offer and is the SDP `m=` port and
   the candidate port. After the remote SDP it installs each remote
   candidate with `AddRemoteCandidate`, then calls `StartDial` (offerer,
   controlling) or `StartAccept` (answerer, controlled) with the remote
   ufrag and pwd; both return the `*ice.Conn` without blocking
   (`transport.go:41-77`). `AwaitConnect` runs later, under the step
   context.
2. `demux`: two `net.PacketConn`s over one `*ice.Conn`, keyed by RFC 7983
   first byte. Bytes 20..63 (DTLS) and 128..191 with RFC 5761 payload type
   outside 64..95 (RTP) go to the RTP side; 128..191 with payload type
   64..95 (RTCP) go to the RTCP side. The local SDP builder refuses dynamic
   payload types in 64..95 (RFC 5761 §4), so the rule is exact. Both sides
   write to the one conn; `WriteTo` ignores the address because ICE fixed
   the pair. The demux exists from `Start` and reports the UDP socket as
   `LocalAddr`; the `*ice.Conn` is attached after `StartDial` /
   `StartAccept`, and reads block until then. Read deadlines are per side
   (diago sets RTP deadlines and clears the RTCP one independently,
   `media_session.go:231-251`, `rtp_session.go:449-456`). `Close` is
   idempotent across both sides: the first call closes the `*ice.Conn` and
   the agent once and unblocks both readers, because diago closes both
   conns (`media_session.go:272-282`). STUN never surfaces: pion/ice
   consumes it.
3. `sdp`: adds to diago's local SDP `a=ice-ufrag`, `a=ice-pwd`,
   `a=candidate` (one per host candidate), `a=rtcp-mux`, `a=mid:0`, session
   `a=group:BUNDLE 0`, and the media proto `UDP/TLS/RTP/SAVPF`; diago already
   writes `a=fingerprint` and `a=setup`. From the remote SDP it parses ufrag,
   pwd, candidates, fingerprint, setup and `a=rtcp-mux`, and rejects the SDP
   before any ICE or DTLS work when any of ufrag, pwd, a candidate, a
   SHA-256 fingerprint, `a=setup` or `a=rtcp-mux` is missing. The mux
   requirement is mediabridge's symmetry rule and keeps RTCP off a second
   component this design does not have. This rides the existing
   `applySDPConfig` / `applySDP` path and the sticky local/remote SDP
   bookkeeping.

In `Diago`:

- `Start`: `media=webrtc` builds the `MediaSession` by struct literal with
  the same `Codecs` default as `NewMediaSession` (`media_session.go:149-159`),
  `Mode`, `Laddr` and `ExternalIP`, then
  `InitWithListeners(demuxRTP, demuxRTCP, &net.UDPAddr{})`, so diago opens
  no sockets of its own; `Mode` is re-set after, since `InitWithListeners`
  forces sendrecv. Then `SecureRTP = 2`, `DTLSConf` with a self-signed cert
  from `generateSelfSignedCert`, and `SDPSetupRole` returning `actpass` for
  an offer and `active` for an answer. diago runs the DTLS client when the
  remote is `passive` and the server when `active`
  (`media_session.go:581-600`).
- Offerer, on the SDP answer: validate and parse → `RemoteSDP` (constructs
  the DTLS conn over the demuxed RTP side; `createConn` does no I/O,
  `emiago/dtls` `conn.go:107-250`) → `AddRemoteCandidate` → `StartDial` →
  attach the `*ice.Conn` → `AwaitConnect` → `Finalize` (DTLS handshake and
  SRTP keying) → `initRTP`. On a WebRTC call a `RemoteSDP` error is the
  step's failure; the existing sites log and continue
  (`diago.go:3717-3721`), which would turn a missing `a=setup` into a
  silent no-op `Finalize`.
- Answerer, on the offer: validate and parse → `RemoteSDP` →
  `AddRemoteCandidate` → `StartAccept` → attach → send the answer, and in
  the same step, once the answer is on the wire, start `AwaitConnect` →
  `Finalize` → `initRTP` in the background. Nothing waits for the ACK: the
  answerer is the DTLS client (`actpass` offer, `active` answer,
  `media_session.go:582-587`) and the offerer's `Finalize` is the server
  side waiting for its ClientHello, so an answerer that handshakes only
  after the ACK and an offerer that ACKs only after `Finalize` would wait
  on each other. rtpengine and FreeSWITCH behave the same way: they start
  DTLS when ICE completes, not when the ACK arrives.
- `AwaitConnect` takes the step context. `Finalize` does not
  (`Handshake()` is `HandshakeContext(context.Background())`,
  `emiago/dtls` `conn.go:255`), so it runs under a goroutine and on step
  expiry the demux is closed. The demux `ReadFrom` returns `net.ErrClosed`
  after `Close`; the DTLS read loop treats that as fatal, hands it to
  `firstErr`, and `HandshakeContext` returns it (`conn.go:1168-1172`,
  `:1192`, `:1213-1216`). `Finalize` clears `onFinalize` after the call
  with no lock (`media_session.go:686-692`), so it has exactly one caller,
  the handshake goroutine, and a failed handshake is final. On the
  offerer that is the 2xx step's failure; on the answerer the failure is
  held and reported by the next media or BYE step, the way a missed media
  packet is today.
- `initRTP` is gated on the handshake: on a WebRTC call it returns until
  `Finalize` has completed, and the handshake goroutine calls it itself
  afterwards. Otherwise the ACK path would start `RTPSession` reading the
  RTP conn while the DTLS handshake reads the same conn, and the
  ClientHello or Finished flight would be consumed as RTP.
- The endpoint exposes `WebRTCState()` (ICE state, handshake done,
  error). `srtp=dtls` reads it: handshake completed with no error. Today's
  `srtp` property passes vacuously for any value but `sdes`
  (`runner.go` `evaluateMediaPropertyForEndpoint`), which is why this needs
  endpoint state rather than SDP. ICE is the property `ice=connected`, the
  same `key=value` shape as `srtp`, rather than a check flag: check flags
  come from collector statistics, and ICE state is not a statistic.
- Remote SDP validation failures and ICE or DTLS errors are recorded on the
  call and surface through those properties and the media checks (no RTP
  flows), rather than failing the SIP step that carried the SDP: the
  response path has no error channel to the step, and a `matchMsg` error
  would hide which message arrived. The demux is closed at `Stop` and on
  endpoint context cancellation, which unblocks a handshake still waiting.
- The endpoint interface gains `AwaitMedia(ctx)`: a media step waits on it
  for both of its endpoints before echo readers, players, recorders or the
  assertion snapshot run, bounded by the step timeout, and fails with the
  leg's error. A plain endpoint returns at once. Without it an
  assertion-only media step evaluated after the runner's fixed 200 ms, and
  echo mode dereferenced a reader that is nil until the handshake.
- A WebRTC leg applies one remote description. A 200 that follows a 183
  with SDP is latched for assertions but not passed to `RemoteSDP`, which
  would replace the DTLS conn and the finalizer while the handshake
  goroutine runs `Finalize` (`media_session.go:587-606`, `:686-692`).
- `ParseRemote` reads session-level attributes and the first audio
  section only, as diago negotiates only that section; another section
  cannot supply a missing audio attribute.
- pion excludes loopback host candidates unless asked
  (`gather.go:578`); the transport includes them when the bind address is
  loopback or wildcard, which the compose DUT and the loopback tests need.
- Fingerprint: diago parses `a=fingerprint` and passes it to the DTLS
  `VerifyConnection`, but `dtlsVerifyConnection` returns nil when no
  fingerprint matches (`media/dtls.go:139-162`: the loop returns nil on a
  match and the function returns nil after it), and the DTLS conn is not
  reachable from outside the package. Upstream PR to diago: return an
  error after the loop. Until it merges, `srtp=dtls` means the DTLS-SRTP
  handshake completed and SRTP is in use; it does not prove the peer
  certificate matched the advertised fingerprint. The README says so.

Known sharp edge: diago's DTLS over an injected `PacketConn` and the
`emiago/dtls` reader behaviour (`StopReaderAfterHandshake: true`) are
not exercised upstream. Phase 3 proves them against rtpengine before PEE.
If that path fails, the fix is an upstream diago PR and this spec is
revised; the ICE and demux units do not change.

### Compose DUT

- `e2e/opensips/Dockerfile`: `OPENSIPS_REF` pinned to `549bcf0a5c` (PEE's
  commit; carries the `proto_wss` TLS-handshake fix). `git clone --branch`
  takes only branch and tag names, so the clone becomes PEE's
  `git init` / `remote add` / `fetch --depth 1 origin <sha>` /
  `checkout FETCH_HEAD` / `submodule update --init --recursive --depth 1`
  sequence (the current `--recurse-submodules --shallow-submodules` must be
  kept). `proto_wss` is added to `OPENSIPS_INCLUDE_MODULES`. `auth`,
  `nathelper`, `registrar` and `usrloc` are in the default build.
  `opensips-recycle.cfg` loads those four too, because `routes.cfg` is
  shared and OpenSIPS refuses a script that calls a function from an
  unloaded module; it gets no wss socket.
- `opensips.cfg`: `socket=wss:0.0.0.0:5063 as 127.0.0.1:5063`; `loadmodule`
  `proto_wss`, `auth`, `nathelper`, `registrar`, `usrloc`;
  `modparam("proto_wss", "require_origin", 1)`; `auth` with
  `username_spec=$var(auth_user)`, `password_spec=$var(auth_pass)`,
  `calculate_ha1=1`. The existing `srv_default` tls_mgm domain serves the
  wss socket. The compose healthcheck gains a TCP listen probe on 5063
  beside the sipsak OPTIONS on 5060, so `--wait` does not pass with
  `proto_wss` missing.
- `routes.cfg`: on `$socket_in(proto) == "wss"`: REGISTER →
  `www_challenge` / `pv_www_authorize`, `consume_credentials`,
  `save("location")` (usrloc in-memory, no `lookup()`: inbound calls to a
  registered user are out of scope); initial INVITE → `proxy_challenge` /
  `pv_proxy_authorize`, `consume_credentials`, `fix_nated_contact`, then
  dispatch. The existing `$sp` dispatch already sends any non-15062 source
  to 15062, so the wss branch exists to force the transport the way the
  TLS branch does: `$du = "sip:127.0.0.1:15062;transport=udp"`. One static
  credential (`alice` / `secret`) in `$var`.
- rtpengine flags key on the SDP body, not on the socket or on dialog
  direction, so the UDP WebRTC scenario and the WSS scenario share them.
  A body carrying `UDP/TLS/RTP/SAVPF` was produced by the WebRTC side and
  travels toward the plain leg; a plain body on a call whose initial offer
  was WebRTC (`$dlg_val(webrtc_caller) = "1"`) travels toward the WebRTC
  side. `$rb` is read before rtpengine rewrites it, at both offer sites and
  in `MANAGE_REPLY`. Toward the plain leg: `rtpengine_offer("ICE-lite=backward
  ICE=remove rtcp-mux-demux SDES=off DTLS=off RTP/AVP replace-origin
  replace-session-connection")` and the same strip flags on an answer;
  toward the WebRTC leg: `UDP/TLS/RTP/SAVPF rtcp-mux-accept replace-origin
  replace-session-connection` on an answer and `ICE=force rtcp-mux-offer
  UDP/TLS/RTP/SAVPF` on a re-INVITE offer. `ICE-lite=backward` makes
  rtpengine ICE-lite toward sipmaid, matching mediabridge. Confirmed in
  rtpengine's log: pair nominated, `DTLS handshake successful`, `DTLS-SRTP
  successfully negotiated using AEAD_AES_128_GCM`. A first version keyed
  on `$DLG_dir` applied the flags to the wrong leg: it was not `upstream`
  on the initial INVITE in the request route after `create_dialog()`.

### Out of scope

- `ws` (plain WebSocket) DUT coverage.
- Trickle ICE, srflx/relay candidates, TURN. Host candidates reach both
  DUTs.
- Video media and data channels. A browser's receive-only video offer is
  signaling only (phase 7): the section is offered and its decline asserted,
  no video flows and an offered video section is always declined.
- Inbound calls to a registered browser user (PEE non-goal).
- Delayed-offer WebRTC calls on the compose DUT (offer in the 2xx, answer
  in the ACK). The routes mark a call WebRTC from the initial INVITE body
  and the sequential path hands only INVITE bodies to rtpengine. A
  browser always offers.
- Wire-side rtcp-mux assertion for non-WebRTC media (`dut-rtcp-mux.md`
  note). The demux unit makes it possible later.

## Phases

1. **WSS transport.** `wss` branch in `Start`; `Origin` through the
   `ws.DefaultDialer` copy; Contact `transport=ws`; model, parser and
   validator; wire test for the upgrade request; compose DUT `proto_wss` +
   wss socket + socket-keyed dispatch; `e2e/tests/dut-basic-wss.md` (INVITE
   over wss, no challenge). Side work: the sipgo `DialerCreate` PR.
2. **Digest credentials.** `domain`, `auth_user`, `auth_pass`; REGISTER
   shape; retry rule; unit tests on header computation against an RFC 2617
   vector; compose DUT auth routes; `dut-wss-register.md`,
   `dut-wss-invite-auth.md`. Depends on 1.
3. **WebRTC media over UDP.** `pkg/webrtc` (ice, demux, sdp) with unit tests (demux
   classification table, close and deadline semantics, SDP round trip,
   remote SDP rejection cases); `Diago` wiring with the offerer and
   answerer sequences above; `srtp=dtls` and `ice=connected` properties;
   compose rtpengine flags; `dut-webrtc-media-udp.md` with bidirectional
   audio and `srtp=dtls` on the UAC. The answerer path is proven by a
   loopback integration test in `pkg/endpoint` with two `media=webrtc`
   Diago endpoints and no DUT, because the compose DUT has no rule that
   turns a plain offer into a WebRTC one toward a callee, and PEE's browser
   path only ever makes sipmaid the offerer. Side work: the diago
   fingerprint PR. Independent of 1 and 2.
4. **Browser path.** `dut-webrtc-wss.md`: REGISTER with challenge, INVITE
   with challenge, WebRTC media, BYE. README attribute and assertion tables,
   AGENTS.md. Depends on 1, 2, 3.
5. **Opus and DTMF.** The two PEE cases the phases above do not cover
   (`webrtcOpus`, `webrtcDTMF`). Design in "Opus and DTMF" below. Depends
   on 3.
6. **PEE scenarios.** `e2e/sip/tests/softphone-*.md` in the PEE repository,
   replacing `softphone.go` and `softphone_webrtc.go`. The tampered-expiry
   REGISTER case is a different credential username, which the scenario
   takes from a setup variable (`auth_user={tampered_user}`). Separate
   cycle.
7. **Video offer.** PEE's `webrtcVideo`: a recvonly VP8 section bundled on
   the audio port, which the far end must answer with port 0. Design in
   "Video offer" below. Depends on 3.

### Video offer

A browser with a video transceiver and no camera offers audio plus
`m=video <audio port> UDP/TLS/RTP/SAVPF 97`, `a=recvonly`, `a=mid:1`, with
the ICE, DTLS and rtcp-mux attributes repeated and `a=group:BUNDLE 0 1`.
`video=recvonly` on a `media=webrtc` participant makes `webrtc.Decorate`
append that section to an offer; an answer never adds a section.

diago's `RemoteSDP` refuses a description with more than one `m=` line and
reads every `a=` line as session-wide (`MediaDirection`, codec and crypto
scans), so a second section would either fail the call or turn its
`a=recvonly` into the audio mode. `pkg/sdp.AudioOnly` splits every remote
description before diago sees it: the session part and the first audio
section go to `RemoteSDP`, and every received description is kept on the
call per dialog (`noteInboundSDP`), applied or only latched, so a
re-INVITE or UPDATE answer and each forked early dialog answer their own
offer. The raw body is still what `@assert.sdp` and `RemoteNegotiatedSDP`
read. An answer declines each other section of its dialog's offer with
port 0 at its offered index (`sdp.Declined`, `sdp.Merge`), keeping `a=mid`
and repeating the offered audio mid so a BUNDLE answer still pairs, which
makes sipmaid as the answerer (loopback tests, the compose UAS behind
rtpengine) produce what FreeSWITCH produces in PEE.

`@assert.sdp.video declined` passes on an `m=video` line with port 0;
`present` and `absent` read the line itself. Proof: `pkg/sdp` and
`webrtc.Decorate` unit tests, the loopback `TestDiagoWebRTCVideoDeclined`
(WebRTC and plain answerers, audio both ways beside the declined section,
a re-INVITE declined again), and `dut-webrtc-video.md` through rtpengine.
The repeated candidate list passes sipgo's 1300-byte UDP limit on a
many-interface host, so `video=recvonly` requires a stream transport
(`video_requires_stream_transport`); the loopback test runs over TLS.
`media=`, `codec=` and `video=` resolve from setup variables, and
`validate.Participants` re-checks the resolved values before endpoints
start, which `Validate` cannot do for a placeholder, and rejects a
placeholder nothing resolved (`unresolved_placeholder`).

### Opus and DTMF

PEE's `webrtcOpus` sends an Opus-only offer and expects G.711 at the far
end both ways; `webrtcDTMF` sends RFC 4733 digits on the WebRTC leg and
expects them at the far end. The compose DUT reproduces FreeSWITCH's part
with rtpengine's transcoder (`rtpengine --codecs`: opus, PCMU and
telephone-event fully supported).

- `codec=opus` participant attribute: the media session's codec list
  becomes `opus` (PT 96, 48 kHz, stereo as diago declares it) plus
  `telephone-event`. The default list is unchanged, and `@media.codec`
  stays the report label it is today, so no existing scenario changes its
  offer.
- Playback: `@media.play UAC=audio/tone-1khz.opus`. A `.opus` file is an
  Ogg Opus stream; its packets go out as RTP with the negotiated opus
  payload type, a 960-sample timestamp step and the marker on the first
  packet, once per play (`@media.play_count` repeats). The Ogg demuxer is in-tree
  (`pkg/audio`, pages, lacing, OpusHead/OpusTags skipped), with the PEE
  asset `tone-1khz.opus` copied to `audio/` as its test vector: pion's
  reader lives in the pion/webrtc module, which this project does not
  otherwise need. Opus is not decoded; what comes back is counted, not
  heard, as PEE does on the browser side.
- DTMF: `@media.dtmf UAC=1234` sends each digit after playback as RFC
  4733 §2.5.1.4 events: five updates then three end packets, 100 ms, the
  telephone-event payload type from the negotiated remote SDP (101 when
  absent), all on the event's start timestamp through diago's
  `WriteSamples`, on the same SSRC as the audio. The receiving side's
  property `dtmf=1234` reads the collector's `DTMFEvents` (end-of-event
  entries, one per start timestamp) and compares the digit string.
- Compose DUT: an Opus-only WebRTC offer toward the plain leg adds
  `transcode-PCMU` to the strip flags, so the UAS is offered PCMU and
  rtpengine transcodes both ways; the answer toward the browser keeps
  opus. Telephone-event passes through. Confirmed at runtime: the UAS
  received 51 G.711 packets with tone energy from a 50-packet Opus
  stream, the UAC received Opus back, and `1234*#` arrived as six
  well-formed telephone-events (packet capture at the DUT).
- `@media.verify both` compares each recording with the file the other
  side played; before, only the legacy single `@media.play <file>` was
  compared, so per-side playback was never verified. The comparison takes
  the best normalized cross-correlation over lags up to half a second: a
  recording starts at the first packet and loses some, and a pure tone at
  zero lag would score by its phase. It costs about half a second per
  3-second recording, acceptable for a media step. A leg that negotiated
  Opus (`Endpoint.NegotiatedCodec`, from the media session, not the SDP
  text) is not compared; an Opus reference compares through the WAV
  rendition beside it.
- Playback follows the negotiated codec: a WAV is encoded to the G.711
  variant in use (PCMU or PCMA, and the recorder decodes by payload type),
  a WAV on an Opus call and an Opus file on a G.711 call are refused.
  Opus packets are paced and timestamped by their own TOC duration, not a
  fixed 20 ms, and the last packet's duration is waited out. DTMF needs
  the peer to have announced `telephone-event/8000`; its payload type is
  added to the session's codec list where the peer's SDP is applied
  (before `initRTP`, since diago's codec list is read-only once RTP runs)
  so diago's writer accepts it, and the stream clock advances in the
  audio codec's rate. A `dtmf=` property (keyed on presence, so an empty
  expectation still reads the stream) creates its own collector and a
  recording on that side, so it works without `@media.verify`; a DTMF
  send error stops and discards the recordings. Benchmark `Session`s take
  the same codec narrowing and playback path.
- Scenarios: `dut-webrtc-opus.md` (UAS `codec=PCMU` and `bidirectional`
  on decoded G.711, UAC `codec=opus` and `ssrc_stable`) and
  `dut-webrtc-dtmf.md` (PCMU, `@media.dtmf UAC=1234*#`, UAS
  `dtmf=1234*#`). The Opus scenario's far end is compared with
  `audio/tone-1khz.wav`, the WAV rendition beside the Opus file; the Opus
  leg itself is counted only.
- `both bidirectional` is two single-leg checks (`runner.go` expands
  `both`), so a DUT that looped each leg back on itself would pass it, and
  playing the same WAV on both sides cannot tell the difference. This
  phase adds a second tone file and the WebRTC scenarios play a different
  tone per side with `@media.verify both`, so the recording on each side
  must correlate with the tone the other side sent.
- Found on PEE's path (FreeSWITCH, not rtpengine): `bidirectional` on the
  Opus leg scored zero energy, since the collector decodes G.711 only, and
  the DTMF scenario saw three of six digits, because FreeSWITCH regenerates
  RFC 4733 events at its own pace and the step stopped recording 200 ms
  after the last send. The collector now counts packets of a codec it
  cannot decode whose payload exceeds a silence frame (`VoicedRecv`,
  `VoicedSent`, more than ten bytes; telephone-events, CN and G.711 are
  excluded), and `bidirectional` accepts those in place of energy only on a
  leg the runner marked `OpaqueCodec` (negotiated codec not G.711), so a
  G.711 leg on a dynamic payload type keeps the energy requirement. After
  the digits go out the step waits for every asserted `dtmf=` string, up to
  five seconds and never past the step timeout (`awaitDTMF`); the
  assertions still decide the outcome. A-law legs now carry energy too.
- A PCMU run under host load scored 0.42 on the browser leg with five of
  seventy-five packets lost. The recorder wrote payloads in arrival order,
  so every lost packet shifted the phase of all that followed: offline,
  five packets removed from the tone score 0.27 against itself, the same
  five as silence 0.97. The recorder now keeps the RTP clock
  (`recordCursor`): silence for a gap (lost packets, or the span a
  telephone-event occupies), late and duplicate packets skipped, a fresh
  timeline on an SSRC change or a jump past one second.

## Decisions

<<<<<<< claude
pion/webrtc `PeerConnection` as the media engine for WebRTC participants.
||| alternative
pion/ice under diago: ICE yields a conn, a demux splits it, diago keeps
DTLS-SRTP and everything above it.
=======
pion/ice under diago. pion/webrtc owns the socket after ICE and exposes only
tracks, which would mean a second implementation of the runner's diago-typed
media contract. pion/ice hands back the conn and the existing stack stays.
>>>>>>> user

<<<<<<< claude
The endpoint answers 401/407 itself and resends.
||| alternative
Challenge and retry are scripted steps; the endpoint only adds the header.
=======
Scripted. Every message on the wire is a step, which the post-test audit
depends on, and the retry's CSeq and ACK are then visible in the diagram.
>>>>>>> claude

<<<<<<< claude
Per-feature attributes: `srtp=dtls ice=full rtcp_mux=true sdp_profile=savpf`.
||| alternative
One switch, `media=webrtc`.
=======
One switch. The combination is what browsers and both DUTs require; the
parts are not useful apart.
>>>>>>> claude

<<<<<<< claude
Carry patched sipgo and diago through `replace` directives until upstream
PRs merge.
||| alternative
Plain module requirements only; `Origin` through the `ws.DefaultDialer`
copy sipgo takes at `NewUA`; fingerprint enforcement waits for the diago PR
and `srtp=dtls` documents what it proves meanwhile.
=======
User: include the Go modules, no forks. The `DefaultDialer` copy gives
`Origin` without a patch, and the fingerprint gap is a documented limit of
one assertion, not of the call path under test.
>>>>>>> user

<<<<<<< claude
Compose DUT stays on the `3.6` branch head.
||| alternative
Pin to PEE's commit `549bcf0a5c`.
=======
Pin. Same `proto_wss` bytes as PEE, and a branch head is not reproducible.
>>>>>>> claude

<<<<<<< claude
Keep PEE's hand-rolled `webrtcVideo` check beside the sipmaid scenarios.
||| alternative
`video=recvonly` and `@assert.sdp.video declined` in sipmaid; every remote
description split so diago sees the audio section only.
=======
sipmaid. One client for the whole browser path, and the split is needed
anyway: diago fails any description with a second `m=` line, so a browser
offering video could not be answered at all before.
>>>>>>> user
