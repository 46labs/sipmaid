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
- `@assert.media <P> srtp=dtls` extends the `srtp=` check. `ice_connected` is
  new. `rtcp_mux_negotiated` is unchanged.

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
  in-dialog requests back over one of them, so scenarios pass; a browser
  would hold one connection. Upstream PR as side work.
- Writes in this cycle: sipmaid only. Dependencies are plain module
  requirements, no `replace`. Three upstream PRs are filed as side work and
  nothing here waits on them: sipgo, so `DialerCreate` is honoured on the
  WS and WSS dials and the WSS pool key matches the other transports;
  diago, so a fingerprint mismatch fails the DTLS handshake. PEE scenarios
  are a later cycle in that repository.

## Design

### Signaling: `transport=wss`

`Diago.Start` gains a `wss` branch beside `tls`:

- Listener: `server.ListenAndServeTLS(ctx, "ws", cfg.Bind, inboundTLS)`. Every
  endpoint listens, as for TLS, because a UAC receives in-dialog requests.
- Client: `WithClientConnectionAddr(host + ":0")`, as for TLS, because the
  bind port belongs to the listener. The transport-pool wait after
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
- rtpengine flags key on the offer, not on the socket, so the UDP WebRTC
  scenario and the WSS scenario share them. At the initial INVITE, an offer
  whose body carries `UDP/TLS/RTP/SAVPF` sets `$dlg_val(webrtc_caller) =
  "1"`. Offer and answer flags are then chosen by that value and by
  direction (`$DLG_dir`, as PEE's `offer_toward_fs`), at both offer sites
  (initial and re-INVITE) and in `MANAGE_REPLY`, because the answer body
  cannot recover the offer profile after rewriting. Toward the plain leg:
  `rtpengine_offer("ICE-lite=backward ICE=remove rtcp-mux-demux SDES=off
  DTLS=off RTP/AVP replace-origin replace-session-connection")`; toward the
  WebRTC leg: `UDP/TLS/RTP/SAVPF rtcp-mux-accept replace-origin
  replace-session-connection` on the answer, and `ICE=force
  rtcp-mux-offer UDP/TLS/RTP/SAVPF` on a re-INVITE offer that travels toward
  it. `ICE-lite=backward` makes rtpengine ICE-lite toward sipmaid, matching
  mediabridge. The flags are confirmed against rtpengine's log in phase 3
  and corrected in the spec if they change.

### Out of scope

- `ws` (plain WebSocket) DUT coverage.
- Trickle ICE, srflx/relay candidates, TURN. Host candidates reach both
  DUTs.
- Video, data channels, multiple `m=` lines.
- Inbound calls to a registered browser user (PEE non-goal).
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
   answerer sequences above; `srtp=dtls` and `ice_connected` checks;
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
5. **PEE scenarios.** `e2e/sip/tests/softphone-*.md` in the PEE repository,
   replacing `softphone_webrtc.go`. Separate cycle.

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
