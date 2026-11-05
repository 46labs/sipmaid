# Teams cert gaps

Status: Implemented in `7390ced` (#40, v0.1.48) and `9631212` (#41, v0.1.49), 2026-10-15. Follows v0.1.47 (sipmaid #37, #38).

## Goal

Let the PEE Teams Direct Routing cert scenarios (`pee/e2e/sip/tests/cert-*`,
written against `~/SBC_Certification_Test_Plan.md`) assert what the test plan
requires, exactly, instead of an approximation that passes without proving it.
The plan's section 5 lists 26 cross-cutting checks; this spec closes the ones
sipmaid cannot express today.

First the gaps that weaken the 22 certs that already run (G1-G4), then the
ones that keep pending certs from running (G5-G8).

## Constraints

- sipmaid only. PEE scenarios follow the tag.
- Every new assertion fails when its property does not hold: each gets a
  negative check (break the property, watch the scenario fail).
- No `time.Sleep` in tests; table-driven Go tests.
- The operator table in `pkg/assert/supported.go` stays the single source of
  what each subject accepts.

## Design

### G1. Repeated headers

A captured message keeps one value per header name, the last one seen
(`hdrs[h.Name()] = h.Value()`), so an assertion on `Record-Route`,
`History-Info` or `Via` reads the bottom entry. Lookup is case-sensitive, so
`@assert.header X-MS-SBC present` misses a DUT that sends `x-ms-sbc:`.

- Captured headers combine repeated rows in message order. A header whose
  grammar is a comma list (RFC 3261 §20 and the extensions that define one:
  History-Info, P-Asserted-Identity, Path, Reason, …) joins with `, `, which
  §7.3.1 defines as equivalent. Any other header joins its rows with a
  newline, since a comma can be part of its value (Date, and the Digest auth
  headers §7.3.1 exempts). sipgo already splits Via, Contact, Route and
  Record-Route into one header object per value; other headers arrive one
  object per row.
- Header names match case-insensitively in the evaluator; capture keeps the
  first spelling seen, so direct lookups such as `headers["Content-Type"]`
  keep working. Compact forms expand at capture (`m` is
  Contact, `v` Via, `f` From, `t` To, `i` Call-ID, `l` Content-Length,
  `c` Content-Type, `k` Supported, `s` Subject, `o` Event, `r` Refer-To,
  `u` Allow-Events, `x` Session-Expires, `b` Referred-By).
- `@assert.header NAME count N`: the number of values. A list header splits
  on commas outside quotes and angle brackets; any other header counts its
  rows. An absent header counts 0.
  `count` is not a Request-URI operator.
- Negative cases: a second row of the same name, a header sent in another
  case, a compact name, a quoted display name with a comma, a wrong count.

### G2. Header URI parts

The plan checks the parts of a header's URI: the Contact host is the SBC
FQDN, only the first Contact's host counts, no Record-Route carries an IP,
Record-Route matches Contact.

- A header subject takes an optional value selector and part:
  `NAME[SEL].PART`. `SEL` is a 1-based index or `*` (every value); with no
  selector it is `1`. `PART` is `uri` (the whole URI), `scheme`, `user`,
  `host`, `port`, `hosttype` (`fqdn`, `ipv4` or `ipv6`), `display`,
  `param.NAME` for a header parameter (`;tag=`, `;index=`, `;expires=`) or
  `uriparam.NAME` for a URI parameter. `NAME[SEL]` alone is the whole value.
  Without a selector a dot starts a part, and an unknown part fails
  validate: reading `Contact.hostype` as a header name would make a
  misspelled `absent` pass. A header name with a dot (legal in a token)
  takes a selector, `X-A.B[1]`, and `X-A.B[*] count N` counts it. A
  `NAME.PART` subject on a message that also carries a header literally
  named `NAME.PART` fails as ambiguous. Parameter names are RFC 3261 tokens.
  - `@assert.header Contact.host equals sbc.example.com`
  - `@assert.header Record-Route[*].hosttype equals fqdn`
- `[*]` passes when every value passes, and on a header with no values: the
  plan's Record-Route rule applies only when Record-Route is present.
  Presence is its own assertion (`present`, `count`).
- `[N]` beyond the last value fails. A part the value lacks (a parameter,
  or an omitted user, port, display name or host) fails every operator but
  `absent`; a `{msg.…}` reference to one fails. Parameter names match case-insensitively
  (RFC 3261 §19.1.4). A value that does not parse fails the assertion, under
  `[*]` too. `count` reads a header, not a part.
- `@assert.ruri.PART` takes the same parts on the Request-URI, parsed as an
  addr-spec (`sip.ParseUri`), so `;user=phone` is a URI parameter there:
  `@assert.ruri.user format ^\+1` and `@assert.ruri.uriparam.user equals
  phone` are the plan's §12.2.1.2 and §12.9 checks.
- A value may reference a part of the same message: `{msg.NAME[SEL].PART}`,
  resolved at evaluation. `@assert.header Record-Route[*].host equals
  {msg.Contact.host}`.
- Values parse with sipgo's `ParseAddressValue`, Via with sipgo's Via
  parser (`scheme` is the transport there).
- `{msg.…}` resolves before any domain evaluates, so a TLS or Request-URI
  assertion can use it too.
- `validate` rejects a malformed subject (`assert_header_subject`), a
  `{msg.…}` reference that names `[*]` or a malformed subject
  (`assert_msg_ref`), and any assertion annotation the parser cannot parse
  or that comes before the first step (`assert_unplaced`). Before, the last
  two were parse warnings and the assertion vanished, so a typo passed.
- Negative cases: absent Record-Route, `[N]` out of range, one bad value
  under `[*]`, an unparseable value, IPv4 and IPv6 literals.

### G3. Assertions on every received message (built)

The plan requires Contact rules on every SBC request and response, and
X-MS-SBC on every OPTIONS and INVITE. Per-step assertions miss any step the
author forgets to annotate.

- `%% @assert.every [at=PARTICIPANT] FILTER header ...` or `ruri ...`, in the
  header before the first step; the rules live on `TestDefinition`.
  `FILTER` is a comma list, any term matching: a method (case-insensitive),
  a status code, a class `1xx` to `6xx`, `requests` or `responses`. `at=`
  limits it to messages one controlled participant received, such as the
  Teams-side leg for "inbound to Microsoft".
  - `%% @assert.every INVITE header X-MS-SBC format ^46labs/PEE/`
  - `%% @assert.every OPTIONS header X-MS-SBC format ^46labs/PEE/`
  - `%% @assert.every requests,1xx,2xx header Contact.host equals {sbc_fqdn}`
- Evaluated after the last step against every message a controlled endpoint
  received that matches the filter. A retransmission is byte-identical to a
  message already checked. Each failing message is reported with its method
  or status and its position in that endpoint's log.
- No matching message fails the rule, so a rule per method requires each
  method: two rules for "OPTIONS and INVITE", not one union.
- Negative cases: zero matches, one failing message among passing ones, a
  missing OPTIONS with the INVITE present, `at=` naming the other leg.
- Built: rules are evaluated after the last step and before cleanup, whose
  BYEs are not the scenario's. A method term matches requests only; a
  response to INVITE is selected by its status or class. Contact on every
  message is `Contact[*].host`, which passes where a response carries no
  Contact. A Request-URI rule over a filter that matches responses fails
  validate. The log keeps headers only while a test declares a rule,
  turned on before endpoints listen. Scenario variables resolve in a
  rule; a message logged without headers fails it. Not in a benchmark:
  each role runs in its own runner and none sees every message.
- The message log keeps each received message's captured headers and
  Request-URI only when the test declares an `@assert.every`, so benchmarks
  pay nothing.

### G4. TLS certificate names (built)

The plan requires the Contact FQDN to match the CN or a SAN of the
certificate the SBC presents, wildcards per RFC 2818 / RFC 6125.

- `@assert.tls.cert_valid_for equals HOST`: `HOST` matches a DNS SAN of the
  peer certificate, or its CN, with the single-label wildcard rule.
  `x509.Certificate.VerifyHostname` does the SAN match; it ignores CN, so CN
  goes through the same call on a copy of the certificate whose only DNS
  name is the CN. An IP `HOST` fails: the plan wants an IP in Contact to
  fail cleanly. `HOST` is usually `{msg.Contact.host}`.
- `@assert.tls.cert_names contains NAME`: one of the certificate's CN and DNS
  SANs equals `NAME`.
- The SBC presents a certificate in both directions: as server when sipmaid
  dials it, and as client when it dials sipmaid. sipmaid's TLS server
  requests a client certificate (`tls.RequestClientCert`, unverified, so
  tests without one still connect).
- The state is the one of the connection the step's message used. Today it
  is endpoint-wide (`lastReceivedTLSState`, `lastSentTLSState`); this phase
  binds it to the message.
- Negative cases: CN-only certificate, exact SAN, one-label wildcard, a
  wildcard spanning two labels, a certificate for another name, no peer
  certificate, an IP host.
- Built: each accepted connection records its handshake under its peer
  address (a per-connection config from `GetConfigForClient`), the call
  keeps the last received message's Source and the last sent one's
  destination (after host overrides). Each reads that connection's state,
  else the dialed one; a new dial to an address drops the handshake
  accepted from it (sipgo's `DialerCreate`). A request between two
  controlled endpoints reads the sender's. The endpoint-wide "last
  accepted handshake" is gone: a response read the wrong connection's
  state. The compose DUT's client domain now presents its certificate, as
  a Teams SBC does, so `dut-basic-tls` checks it on both legs.

### G5. SDES key format (built)

`@assert.sdp crypto` checks only the suite name.

- `@assert.sdp.crypto format rfc4568`: every `a=crypto` line has a numeric
  tag, a known suite and `inline:` key params whose base64 decodes to that
  suite's key‖salt length (30 bytes for AES_CM_128_HMAC_SHA1_80/32, 46 for
  AES_256_CM_HMAC_SHA1_80/32, 28 for AEAD_AES_128_GCM, 44 for
  AEAD_AES_256_GCM), with an optional lifetime (`2^n` or decimal) and
  `MKI:length` (RFC 4568 §6.1, §9.2; RFC 6188; RFC 7714). No `a=crypto`
  line fails.
- `format rfc4568 lifetime` also requires the lifetime the plan's §13.2
  shape carries. The suite itself stays `@assert.sdp.crypto contains
  AES_CM_128_HMAC_SHA1_80`.
- Negative cases: no crypto line, a bad second line, invalid base64, valid
  base64 of the wrong length, a malformed or missing lifetime, a malformed
  MKI.

### G6-G8, designed before their phase

- **G6. Participant without RTCP** (built): `rtcp=off`, for the trunk that
  sends no RTCP in 11365-11368.
  - The call runs on sipmaid's transport, which drops RTCP writes; the RTCP
    dispatcher reports none as sent, so capture and the collector show the
    wire. diago's report ticker is unexported, so the write is where it
    stops.
  - `validate` rejects any value but `off`, and `off` with `rtcp_mux=true`
    or `media=webrtc`.
  - The compose DUT relays RTCP and generates none, so with a silent trunk
    the Teams side gets none (`dut-rtcp-silent-trunk`). rtpengine's
    `generate RTCP` consumes and regenerates all RTCP, which is 11365/11366's
    terminated behavior, not 11363/11364's passthrough: whether PEE passes
    11367 is the cert's finding, not sipmaid's.
  - PEE's pending 11367 asserts `UAS rtcp_absent`, which reads what the
    trunk received (the Teams side's RTCP, relayed). The trunk is silent by
    `rtcp=off`; the cert's check is `UAC rtcp_present`.
- **G7. SRTP on the wire** (built): the "SRTP secure" check (§5.8) and
  "SRTCP continues during hold" (11411-11416).
  - An `srtp=sdes` call runs on sipmaid's own sockets (the rtcp-mux
    transport, mux off unless `rtcp_mux=true`). At each commit point the
    transport keys its own pion context from the remote `a=crypto` line
    diago keys from (the first of the session's suite) and decrypts a copy
    of every inbound datagram, counting authenticated and failed RTP and
    RTCP. diago drops an SRTCP that fails silently, so this is the only
    place a plaintext or wrong-key RTCP shows.
  - The runner reports the counts between a media step's start and end.
  - `srtp_secure`: authenticated RTP and no failure in the step.
    `srtcp_present`: authenticated SRTCP in the step. Both need `srtp=sdes`
    (`srtp_check_participant`).
  - A re-INVITE on an SDES call now reaches media. diago's `Fork` drops
    `SecureRTP` and `SRTPAlg`, which is why SDES calls were not forkable;
    the fork now inherits them and keys itself from the exchange. Before,
    the answer to an `a=inactive` hold came from the running session as
    `sendrecv` (RFC 3264 §6.1 requires `inactive`).
  - diago base64-decodes everything after `inline:`, so a key with a
    lifetime or MKI (`inline:KEY|2^31`, the plan's §13.2 shape) failed the
    call. sipmaid strips them before diago sees the description; the
    transport reads the full form.
  - A hold re-INVITE now reaches media in both directions. The fork renders
    the `@sdp.direction` asked for, so its render can be the wire; before,
    a direction edit kept the old re-INVITE, and on an SDES call the
    offerer then never took the answerer's new key (resumed audio failed
    to decrypt on loopback). An SDES offer sends the fork's last render,
    the key the fork encrypts with, and compares renders without their
    `a=crypto` lines.
  - Upstream (diago): `Fork` drops SDES state, keys in `inline:` cannot
    carry a lifetime, AES-256 is spelled `AES_CM_256_HMAC_SHA1_80`, and only
    30-byte keys are accepted.
- **G8. Audio at connect** (built): the plan's "no >Xms clipping at answer"
  (§3.3, item 22) and 11610.
  - `onset=<duration>`: X's first received packet carrying sound arrived
    within the bound of the first one the peer sent (both collectors, one
    clock). A G.711 packet carries sound above an RMS of 64; another codec,
    by `isVoicedOpaque`. A start the DUT clipped is a late onset.
    `no_clipping` (sample saturation) is not this; PEE's pending 11610 uses
    it.
  - A negative onset beyond 1ms of stamp skew (sound heard before the peer
    sent any) fails: it is audio from an earlier window.
  - sipmaid had no early media: both sides armed RTP on the ACK, and a UAS
    could not put SDP on an unreliable 18x (generation runs for an offer or
    answer only). `@sdp.preview` renders the answer as an RFC 6337 preview
    with no offer/answer change and arms RTP once sent; a UAC arms RTP when
    an 18x previewing the answer to its offer applies. One previewing an
    offer (a delayed-offer INVITE) is neither applied nor arms anything (a
    WebRTC leg would start its handshake on it): the 2xx's offer must still
    apply. A 2xx whose SDP differs from the preview is latched, not
    applied, as before.
- **G9. Requests over a window**: requests the DUT sends on its own (OPTIONS
  to each datacenter), their count and spacing per target, and peer-up
  behavior, for 11111. "No call load-balancing across datacenters" is an
  INVITE-distribution check in the same phase.

## Out of scope

- PEE: activating the certs whose blockers are now closed, DUT configs
  (multi-datacenter, rtpengine transcoding), and the SBC defects behind
  11540 and 11580.
- Conference escalation (11910-11950) and media bypass (ICE lite, ICE
  restart).

## Phases

Ordered by how many cert-plan tests each unblocks, after the two that make
the running certs exact:

1. G1: combined repeated headers, case-insensitive and compact names,
   `count`.
2. G2: header URI parts and `{msg.…}` references; unplaced assertions fail
   validate.
3. G7: SRTP on the wire and SRTCP (the hold family 11411-11416, and §5.8 on
   every media cert).
4. G6: participant without RTCP (11365-11368).
5. G8: audio at connect (11610).
6. G3: `@assert.every` (11320, 11121).
7. G4: TLS certificate names (11320).
8. G5: SDES key format.
9. G9: requests over a window (11111, also blocked on a three-datacenter
   DUT in PEE).
10. Simplicity pass over the branch: duplication, complexity, stdlib over
    hand-rolled code, comments cut.

## Decisions

- Repeated headers combine rather than keep a list: RFC 3261 §7.3.1 makes
  the comma-joined form equivalent for list headers, and every existing
  operator keeps working on it. Non-list headers keep row boundaries with a
  newline, which an unfolded header value cannot contain.
- Report cells escape `|` and line breaks: an SDES `inline:…|2^31` value
  already broke the assertion table.
- `@assert.every` reads the message log, not step contexts, so unscripted
  messages are checked too.
- `{msg.…}` is namespaced so it cannot collide with a scenario variable;
  unknown `{…}` keys already survive substitution.
- `[*]` passes with no values (universal quantification) rather than
  failing: the plan's Record-Route rule is conditional on presence, and
  header assertions have no OR. A required header pairs it with `present`.
- An unplaced assertion is a validate error, not a warning: a misspelled
  annotation used to drop the check and pass.
