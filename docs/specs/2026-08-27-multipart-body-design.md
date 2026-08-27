# Multipart SIP bodies: construction and per-part assertions

## Goal

Send and validate `multipart/mixed` SIP bodies carrying SDP alongside
`application/pidf+xml`, so NG911 location conveyance (RFC 6442) can be
certified end to end against a DUT.

Three capabilities:

1. Multipart body construction via `@body.part`.
2. Per-part assertions via `@assert.body.part`, including part headers
   (`Content-ID`, `Content-Disposition`).
3. Part-count assertions, to catch a DUT emitting a duplicate SDP part.

## Test topology

The UAC constructs the multipart INVITE. The DUT passes the PIDF-LO
through. The UAS on the egress leg receives it and asserts the location
object survived transit.

```mermaid
sequenceDiagram
  participant UAC
  participant DUT
  participant PSAP
  UAC->>DUT: INVITE (multipart: SDP + PIDF-LO)
  DUT->>PSAP: INVITE (multipart passed through)
  Note over PSAP: assert parts, Content-ID, count
  PSAP->>DUT: 200 OK
  DUT->>UAC: 200 OK
```

The egress endpoint must answer the INVITE for the call to complete, so
it must locate the offer SDP inside the multipart body. Receive-side
support is therefore required, not optional.

## Constraints

- Mermaid annotations are single-line (`parser.go` splits on `\n`, no
  continuation). PIDF-LO XML is multi-line, so part content comes from a
  file reference, not inline text.
- `@body.type` / `@body.content` / `@body.file` keep their current
  single-part behavior unchanged.
- No existing scenario sends or receives multipart, so no scenario
  regresses.
- Construction annotations (`@body.part`) precede their step line;
  assertions follow it. This is the existing convention, not a new one.
- A multipart SDP + PIDF-LO INVITE exceeds the UDP MTU, so NG911
  scenarios run over TLS (RFC 3261 §18.1.1). The e2e DUT listens on UDP
  5060 and TLS 5061, with no plain TCP.
- `Step.Headers` is a `map[string]string` (`parser.go:661`), so repeated
  `@header` lines of the same name overwrite. Scenarios needing multiple
  `Call-Info` values (RFC 7852 additional data) must comma-combine them
  into one line. Out of scope to fix here.
- `urn:service:sos` as a Request-URI is out of scope. `diago.go:1388`
  hardcodes `Scheme: "sip"` and no `urn:` support exists. It is
  unrelated to multipart carriage and only matters if a DUT leg actually
  presents the URN form.

## Syntax

```mermaid
sequenceDiagram
  %% @name ng911-pidf-passthrough
  %% @participant.UAC bind=0.0.0.0:15060 transport=udp
  %% @participant.PSAP bind=0.0.0.0:15062 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:15070

  participant UAC
  participant DUT
  participant PSAP

  %% @header Geolocation: <cid:target123@atlanta.example.com>;inserted-by=endpoint
  %% @header Geolocation-Routing: yes
  %% @body.part application/sdp generated
  %% @body.part application/pidf+xml file=fixtures/pidf-lo.xml cid=target123@atlanta.example.com disposition=by-reference;handling=optional
  UAC->>DUT: INVITE

  DUT->>PSAP: INVITE
  %% @assert.body.type equals multipart/mixed
  %% @assert.body.parts count 2
  %% @assert.body.part application/sdp count 1
  %% @assert.body.part application/pidf+xml contains civicAddress
  %% @assert.body.part application/pidf+xml header Content-ID equals target123@atlanta.example.com
  %% @assert.body.part application/pidf+xml header Content-Disposition contains by-reference
  %% @assert.header Geolocation present
  %% @assert.sdp.direction sendrecv

  PSAP->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>PSAP: ACK
```

### Construction

`@body.part <content-type> [generated] [file=PATH] [cid=ID] [disposition=VALUE]`

One line per part. Body order follows annotation order. Presence of any
`@body.part` switches Content-Type to `multipart/mixed;boundary=...`.

- `generated` marks the part filled with the live SDP from
  `mediaSess.LocalSDP()`. Step-level `@sdp.*` overrides still apply to it.
- `file=` loads part content from disk.
- `cid=` emits `Content-ID: <ID>`, referenced by a `Geolocation` header
  `cid:` URL per RFC 6442.
- At most one `generated` part per step. Zero is legal, and expresses the
  negative test of a multipart INVITE with no SDP.

`@body.part` is mutually exclusive with `@body.content` / `@body.file` /
`@body.type` on the same step. Validate rejects a step carrying both
rather than resolving a precedence order.

### Assertions

Parts are selected by content type. Selection matches type/subtype
case-insensitively and ignores parameters, so `application/pidf+xml`
matches a part declaring `application/pidf+xml;charset=utf-8`.

| Form | Meaning |
|---|---|
| `@assert.body.parts count N` | Total part count |
| `@assert.body.part <type> count N` | Count of parts of that type |
| `@assert.body.part <type> <op> [value]` | `present`, `absent`, `contains`, `matches`, `equals` against part content |
| `@assert.body.part <type> header <Name> <op> [value]` | Assert a part header |

Selection by content type rather than index keeps scenarios independent
of part ordering, which no RFC guarantees. Duplicate parts are addressed
by `count`, which is the assertion that matters for the duplicate-SDP
defect.

A part assertion against a non-multipart body fails with "body is not
multipart", naming the actual content type. It does not treat the whole
body as a single implicit part, because that would let a scenario
asserting on a multipart structure pass against a DUT that flattened it.

When a selector matches two or more parts, any operator that inspects a
single part fails as ambiguous, naming the match count. That covers
`equals`, `contains`, `matches`, and every `header` form. It is the same
rule as the SDP descend, and it is what makes a duplicate part visible
to a scenario that never thought to count: silently checking the first
match would let `@assert.body.part application/sdp contains a=sendrecv`
pass against a body with two SDP parts.

`present`, `absent`, and `count` are cardinality operators and are
defined at any match count: `present` holds for one or more, `absent`
for zero. They have no "which part" to resolve, so ambiguity does not
apply. `count` is rejected on a `header` subject, where it would
otherwise report the number of matching parts rather than anything about
the header.

### Interaction with existing assertions

`@assert.sdp.*` descends into the single `application/sdp` part when the
body is multipart. Zero SDP parts fails with "no SDP part"; two or more
fails as ambiguous rather than selecting one. Today `EvaluateSDP`
(`sdp.go:18`) line-splits the whole body and prefix-matches, so against a
multipart body it scans across MIME boundaries and unions both SDP parts
silently. Descending makes the duplicate-part defect fail loudly on any
existing SDP assertion.

`@assert.body.type` strips Content-Type parameters before comparison, so
`equals multipart/mixed` matches against a generated boundary.

`@assert.body.content` stays literal against the raw body, as the escape
hatch for inspecting MIME framing itself.

## Implementation

| Where | Change |
|---|---|
| `pkg/mime` (new) | Assemble `[]Part` to bytes plus boundary; parse Content-Type plus body to `[]Part` |
| `types.BodyConfig` | Add `Parts []BodyPart{ContentType, File, Content, CID, Disposition, Generated}` |
| `types.AssertRule` | Add `Selector`; a part rule carries both a selector and a subject |
| `pkg/parser` | `@body.part` attributes; `@assert.body.part` and `@assert.body.parts` |
| `pkg/validate` | File exists, at most one `generated` part, count value numeric |
| `types.AssertOp` | Add `count`; no existing operator covers it |
| `diago.go:1530` | Suppress SDP auto-attach when `Parts` present; stash the generated SDP |
| `applyStepPayload` | Assemble multipart when `Parts` present; stashed SDP threaded in |
| `diago.go:1590` | Gate the OfferState transition on extracted SDP, not `len(req.Body())` |
| `diago.go:2830-2846` | Same gate on the response path; assembly must precede the state decision |
| `pkg/assert/multipart.go` (new) | Part selection, count, header and content operators |
| `runner.go:223` | Split body into parts once per step, dispatch part rules |
| `runner.go:1112` | Resolve variables in part fields, as `StructuredBody.Content` already is |
| `assert/sdp.go` | Descend into the single SDP part; error on zero or 2+ |
| `assert/body.go` | Strip Content-Type parameters for `body.type` comparison |
| Body-to-SDP sites | Per-site extraction policy, below |

### Offer/answer state is the real hazard

The naive reading is that a multipart body fails SDP detection. It does
not. `applyInboundSDPRole` (`diago_sdp.go:378`) gates only on
`len(body) == 0`, so a received multipart INVITE is treated as SDP,
**transitions OfferState**, and only then fails in `RemoteSDP()`. The
failure mode is a silently wrong offer state, not an absent one.
`hasSDPShape` (`diago.go:4172`) is used only for server-created-call
media gating and the outbound sticky-SDP latch, not for mainline
classification.

The send side has the mirror defect. `diago.go:1590` gates the
transition on `len(req.Body()) > 0`, so a multipart body carrying only
PIDF-LO and no `generated` part would record an SDP offer that was never
sent. The response path repeats it at `diago.go:2830-2846`, which
decides state from `len(sdpBody) > 0` *before* `applyStepPayload`
replaces the body at `2949`.

Every one of these gates moves from "is there a body" to "is there an
extracted SDP part".

### Per-site extraction policy

`sdpFromBody(contentType, body)` returns the `application/sdp` part of a
multipart body, the body itself when the content type is `application/sdp`
or absent, and nothing when the content type is a non-SDP singlepart. The
absent-content-type case stays permissive for compatibility with the
current implicit-SDP assumption. Returning every non-multipart body
unchanged would let an `application/pidf+xml` singlepart masquerade as
SDP.

The call sites are not homogeneous and do not take a blanket
pass-through:

| Sites | Job | Policy |
|---|---|---|
| `diago.go:857`, `1846` | Inbound role transition | Transition only when extraction yields SDP |
| `diago.go:3435`, `3477` | `RemoteSDP()` parse | Pass the extracted part |
| `diago.go:2109`, `3125` | Hold-direction scan | Scan the extracted part; no SDP means not held |
| `diago.go:3499` | Delayed-offer ACK latch | Latch the extracted part, not the raw MIME blob |
| `diago.go:4162`, `1590`, `2976` | Outbound sent-body latch and gates | Latch and gate on extracted SDP |
| `session.go:85` | Server-call media allocation | Allocate when extraction yields SDP |

`LastReceivedBody` continues to return the raw multipart body, so
assertions see the full message.

### Parser choice

Assembly uses stdlib `mime/multipart` (`Writer.SetBoundary` for a
deterministic boundary, `CreatePart` for per-part headers).

Parsing uses the same stdlib reader, incrementally. `multipart.Reader`
errors on a missing closing `--boundary--`, but `NextPart()` returns
parts one at a time, so the caller keeps every part read before the
error and records the framing error alongside them. That gives a
certification harness the malformed-body tolerance it needs without a
hand-written splitter and its boundary-collision, folded-header, CRLF,
and nested-MIME risk.

## Phase plan

1. `pkg/mime`: assemble and parse, including partial-parse retention on a
   framing error. Unit tests only, no wiring.
2. Types, parser, validate: `Parts`, `Selector`, the `count` operator,
   variable resolution in `resolveStep`, and the mutual-exclusion check
   against `@body.content` / `@body.file` / `@body.type`. Annotations
   parse into structs, no runtime behavior change.
3. Send side: emit multipart on requests and responses, with the
   OfferState gates moved to extracted SDP. Verified by capture.
4. Assert side: per-part assertions, counts, ambiguity failure, SDP
   descend.
5. Ingress: per-site extraction policy; multipart calls negotiate media.
6. e2e: the NG911 pass-through scenario, plus a duplicate-SDP negative
   test where a sipmaid endpoint emits two SDP parts to prove the count
   assertion catches it.

Phases 3 and 4 are independent of each other. Both depend on 1 and 2.
Phase 6 depends on 3, 4, and 5.

Phase 3 covers both request and response assembly. The response path
decides OfferState at `diago.go:2830-2846` before `applyStepPayload`
replaces the body at `2949`, so assembly and the state gate have to be
reordered together rather than left to phase 5.

## Decisions

- **Parts are addressed by content type, not index.** Ordering is not
  RFC-guaranteed. Duplicates are handled by `count`, which is the
  assertion the duplicate-SDP defect actually needs.
- **The SDP part is listed explicitly** via `generated` rather than
  auto-inserted. A certification harness lives on negative tests, and
  explicit listing lets scenarios author the broken shapes (no SDP part,
  PIDF ahead of SDP, two SDP parts) rather than only detect them.
- **Receive-side support is in scope.** The egress endpoint receives the
  passed-through PIDF-LO and must answer the INVITE, which requires
  finding the offer SDP inside the multipart body.
- **Extraction is per-site, not a blanket pass-through.** Reversed after
  the codex review: the call sites do four different jobs (role
  transition, `RemoteSDP` parse, hold scan, outbound latch) and a single
  uniform helper is wrong for them. The earlier "apply uniformly"
  argument was mistaken.
- **OfferState gates move from body presence to extracted SDP presence.**
  `applyInboundSDPRole` treats any nonempty body as SDP, so multipart
  produces a false offer transition rather than a missed one. The same
  defect exists outbound at `diago.go:1590` and on the response path at
  `2830-2846`.
- **Part content comes from files, not inline text.** Annotations are
  single-line and PIDF-LO XML is not.
- **Both directions use stdlib `mime/multipart`.** Reversed after the
  codex review: `NextPart()` is incremental, so retaining the parts read
  before a framing error gives malformed-body tolerance without a
  hand-written splitter. The custom splitter was over-engineered.
- **No `cid=` selector.** Content type alone identifies a part. Repeated
  same-type parts are not in this deployment, and ambiguity failure
  covers the duplicate case that is.
- **`@assert.sdp.*` fails on 2+ SDP parts rather than selecting one.**
  Selecting the first would hide the exact defect being tested.
- **The duplicate-SDP defect is reproducible sipmaid-to-sipmaid.**
  Explicit construction lets an endpoint play the emitting role, so no
  FreeSWITCH instance is needed in `e2e/`.
