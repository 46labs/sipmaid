# sipmaid

SIP/RTP test framework where tests are Mermaid sequence diagrams. Pure Go, powered by [sipgo](https://github.com/emiago/sipgo) and [diago](https://github.com/emiago/diago).

## How it works

Define a test as a Mermaid sequence diagram in a `.md` file. Each arrow is a SIP message. Annotations add assertions, media analysis, and benchmark configuration.

```mermaid
sequenceDiagram
  %% @name tls-1-2-only
  %% @timeout 30s
  %% @participant.UAC bind=10.0.0.2:5060 transport=tls
  %% @participant.DUT type=passthrough target=10.0.0.1:5061 transport=tls
  %% @participant.UAS bind=10.0.0.2:5062 transport=tls

  participant UAC
  participant DUT
  participant UAS

  %% @assert.tls.version range >=1.2
  UAC->>DUT: INVITE
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 3s
  %% @assert.media both bidirectional ssrc_stable
  Note over UAC,UAS: RTP Media

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```

After the last step, every SIP message an endpoint sent or received must
match a step of the same kind, or the test fails. A 100 Trying to an INVITE
is the exception when no step scripts it: an INVITE transaction sends one
by itself when its 2xx takes over 200 ms (RFC 3261 §17.2.1), so whether it
arrives depends on timing, not on the behaviour under test. A scripted 100
is still required.

## Install

Releases carry binaries for Linux and macOS, amd64 and arm64, with
`checksums.txt`, and a multi-arch image:

```bash
# Binary, from https://github.com/46labs/sipmaid/releases
tar xzf sipmaid_<version>_linux_amd64.tar.gz sipmaid
./sipmaid version

# Container: distroless, nonroot, working directory /work
docker run --rm --network host --user "$(id -u):$(id -g)" -v "$PWD:/work" \
  ghcr.io/46labs/sipmaid:<version> run tests/

# From source
go install github.com/46labs/sipmaid/cmd/sipmaid@latest
go build ./cmd/sipmaid
```

The container needs `--network host`: SIP and RTP bind host ports, and a
port range published through Docker's NAT rewrites the addresses SDP and
`Contact` carry. `--user` lets it write `results/` into the mounted
directory. Paths in scenarios (audio, certificates) resolve under `/work`.

A release is a `v*` tag: `.github/workflows/release.yml` runs GoReleaser
(`.goreleaser.yaml`). `goreleaser release --snapshot --clean` builds the
same archives and per-platform images locally, without publishing.

## Usage

```bash
# Validate test definitions (parse + validation, no execution)
sipmaid validate tests/*.md

# Run a functional test (real SIP + RTP)
sipmaid run tests/media-call.md

# Run all tests in a directory (plans in it are skipped; name them to run)
sipmaid run tests/

# Run a test plan: one provision, many scenarios and checks. Its hooks must
# be registered, so plans usually run from an embedding binary.
sipmaid run plans/microsoft.md
sipmaid validate tests/plans/example.md

# Filter by tags
sipmaid run --tags smoke tests/

# Machine-readable run report, for CI and alerting
sipmaid run --json report.json tests/
sipmaid run --json - tests/          # one prefixed line on stdout

# Override a benchmark's rate, call count or duration (in a ramp, only
# --duration applies, to every tier)
sipmaid run --cps 200 --calls 10000 --duration 1m bench.md

# Reports and pcaps somewhere other than results/ (one per concurrent run)
sipmaid run --results-dir results/a tests/

# Set {key} in scenarios; wins over plan and setup hook variables
sipmaid run --var uas=10.0.0.5 --var port=5060 bench.md

# Run one side of a scenario; the other side runs on another host
sipmaid run --as UAS call.md
sipmaid run --as UAC --var uas=10.0.0.5 call.md
```

### Split across hosts

`--as NAME[,NAME...]` starts only the named participants. The scenario's
other controlled participants run elsewhere, with `--as` naming them: this
process sends to their `target` (else their `bind`) and runs only the steps
its own participants send or receive, as a role in a benchmark does. A step
between two participants that run elsewhere is skipped. A step's
assertions are judged where its receiver runs, on what arrived (an
`@assert.identity` on a response where its sender, the verifier, runs); its
`@action`s run where its sender runs (its receiver, when a DUT sends it; the
first controlled participant, for a media step with no participants), so
each runs once, and the variables an action sets reach only that side.
`@assert.every` needs `at=`, judged where that participant runs, and
`@assert.refreshes` is rejected, as is `@assert.options` without `at=`. Checks that compare two legs (`onset`, `rtcp_passthrough`,
`rtcp_terminated`) are rejected in any split, even one that runs both legs.
Each side writes its own reports; the run
report's `dialogs` carry the Call-IDs that join them.

A participant meant to run elsewhere carries a `target` other hosts reach;
on its own host it binds `bind` and the target is unused:

```
%% @participant.UAC bind=0.0.0.0:5060 advertise_sip={uac}
%% @participant.UAS bind=0.0.0.0:5060 advertise_sip={uas} target={uas}:5060
```

```bash
sipmaid run --as UAS --var uas=10.0.0.5 call.md    # on 10.0.0.5, started first
sipmaid run --as UAC --var uas=10.0.0.5 --var uac=10.0.0.4 call.md
```

A benchmark splits the same way. The side without the client (the INVITE's
sender) serves: it answers calls and judges its steps until the first of
SIGINT or SIGTERM, `@calls` (or `--calls`) calls answered and ended, or
`@duration` (or `--duration`) since its first INVITE, then waits for the
calls in flight, the scenario's `@timeout` at most; one still running
then fails. A call arriving after the stop is answered but not judged, and
is cut off when the serve exits; the client's report counts it. A ramp is served as one
run of its tiers' durations summed. Its report is the server role's, marked
`server only` (`server_only` in `--json`), against `@pass.threshold`; the
client's report counts its own side.

```bash
sipmaid run --as UAS --var uas=10.0.0.5 bench.md    # on 10.0.0.5, started first
sipmaid run --as UAC --var uas=10.0.0.5 --var uac=10.0.0.4 bench.md
```

### Machine-readable output

`--json` writes a **run** report, not a list of scenario results. That
distinction matters: a suite whose `@setup.run` hook fails produces no scenario
results at all, and that is the most common way a suite fails in CI. Such a run
still yields a complete report:

```json
{
  "phase": "setup",
  "passed": false,
  "duration_ms": 41200,
  "totals": {"selected": 40, "ran": 0, "passed": 0, "failed": 0, "skipped": 0},
  "setup_error": "setup \"pee.provision\" failed: auth: token exchange: status 401",
  "scenarios": []
}
```

A completed run reports each scenario with a rendered `reason`, so a consumer
never has to work out which step or assertion broke first:

```json
{
  "phase": "complete",
  "passed": false,
  "totals": {"selected": 40, "ran": 40, "passed": 38, "failed": 2, "skipped": 0},
  "scenarios": [
    {
      "name": "refer-ringback",
      "file": "tests/refer-ringback.md",
      "passed": false,
      "duration_ms": 5341,
      "reason": "assert header.status: expected 200, got 480",
      "failed_step": {"index": 4, "dialog": "uac", "label": "200 OK", "error": "assertion failed"},
      "failed_assertions": [
        {"step_index": 4, "dialog": "uac", "domain": "header", "subject": "status",
         "operator": "==", "expected": "200", "actual": "480"}
      ],
      "dialogs": [
        {"participant": "UAC", "dialog": "uac", "call_id": "4c1a5e0f-9d3b"},
        {"participant": "UAS", "dialog": "default", "call_id": "devdev01_6D4L"}
      ]
    }
  ]
}
```

| Field | Why it is there |
|-------|-----------------|
| `phase` | `setup` if no scenario ran because setup failed, else `complete`. Tells the two failures apart that a consumer most needs to distinguish. |
| `passed` | True only if a scenario ran, every scenario passed, and no setup or run-level error occurred. A tag filter that matches nothing is **not** a pass. |
| `totals.selected` vs `.ran` | `selected` counts scenarios past the tag filter. `selected > 0` with `ran == 0` is a setup death; `selected == 0` is a tag filter that matched nothing. |
| `setup_error` | Recorded once, however many scenarios it aborted. A hook that caches its first failure returns it to every later scenario. |
| `errors` | Run-level faults that are not a verdict: an unreadable file, a parse error, a validation error, a failed teardown. |
| `reason` | One line naming the failure. A failed assertion wins over the step that carried it; the step is the fallback for a timeout or transport failure, which produces no assertion. |
| `dialogs` | Each controlled participant's dialogs with their Call-IDs, passed or failed, to find the call in the system under test's CDRs and captures. Behind a B2BUA each end reports its own leg's. Not for benchmarks. |

Durations are milliseconds, never Go's nanoseconds.

With `--json -` the report is a single line prefixed `SIPMAID_JSON `, because
the human output shares stdout, and a container has no second stream. Cut it back
out with:

```bash
sed -n 's/^SIPMAID_JSON //p' suite.log | jq -r '
  if .phase == "setup" then "SETUP failed: \(.setup_error)"
  elif .totals.ran == 0 then "NOTHING RAN: \(.errors // ["no scenario matched the tag filter"] | join("; "))"
  else "\(.totals.failed)/\(.totals.ran) failed",
       (.scenarios[] | select(.passed | not) | "• \(.name): \(.reason)")
  end'
```

Three branches, because a run can fail in three shapes: setup died, nothing ran
(an empty directory, an unreadable path, a tag filter that matched nothing), or
scenarios ran and some failed. `scenarios` is always an array, never null, so
`.scenarios[]` is safe on any report.

With a path, the file is indented instead, since a file is read by a person at
least as often as by a tool.

## Test plans

A plan provisions once, runs scenarios and checks in order, and tears down
once. It is a `.md` file whose Mermaid block is a `flowchart`: the nodes draw
the run, and `%% @` lines below a node attach entries to it. See
[`tests/plans/example.md`](tests/plans/example.md).

````markdown
```mermaid
flowchart LR
  %% @name microsoft
  %% @setup.run pee.provision
  %% @setup.params teams-trunks
  %% @on_failure stop

  setup(["Provision"])
  opt["OPTIONS"]
  %% @run ../tests/cert-11112-options-responder.md
  rated{{"Rated report"}}
  %% @check pee.assert {"mode": "assert-rated-report"} after=cert-11112-options-responder
  more[["More"]]
  %% @include more.md
  teardown(["Teardown"])

  setup --> opt --> rated --> more --> teardown
```

```json teams-trunks
{"trunk_groups": [{"name": "teams-tls", "transport": "tls"}]}
```
````

| Key | Meaning |
|---|---|
| `@name` | Plan name; defaults to the file's base name. |
| `@setup.run`, `@setup.params` | One `setup.Func`, run once before the first entry. Params are inline JSON or the name of a `json <name>` block in the file. |
| `@teardown.run`, `@teardown.params` | As for a scenario; default is the setup hook's `Teardown`. |
| `@teardown.timeout` | Bound on plan teardown. Default `5m`. A timeout skips the rest of the run. |
| `@on_failure` | `continue` (default) or `stop`: skip the remaining entries after a failure. Teardown runs either way. |

| Entry | Meaning |
|---|---|
| `@run <path>` | A scenario, relative to the plan. |
| `@check <name> [json] [after=<s>,...] [tags=<t>,...]` | A registered `setup.Check`. `after=` names earlier scenarios by `@name`; the check is skipped when one failed. |
| `@include <path>` | Another plan's entries, spliced here. It runs on this plan's setup and must declare the same setup or none. |

An entry attaches to the node declared, with a shape, on the line above it.
Setup variables reach every scenario; a scenario's own `@setup.run` variables
win the merge for that scenario. Everything (parse, includes, scenario
validation, registered hooks and checks) is checked before setup runs.

Register checks beside setup hooks in the embedding binary:

```go
sipmaid.RegisterSetup("pee.provision", provision)
sipmaid.RegisterCheck("pee.assert", assertions)
```

Each plan writes `results/plans/<name>.md`: the flowchart with nodes colored
passed, failed or skipped, and a table of every entry with its duration and
reason. A plan report replaces only an earlier plan report. In `--json`, plans
appear under `plans`, scenarios they ran carry `plan`, and `totals.checks`
counts checks.

## Actions

`%% @action NAME [JSON]` runs a registered `setup.Action` before the step
below it: a change to the DUT in the middle of a call, such as a trunk
group's REFER policy turned off. It gets the raw JSON params and the
scenario's variables; a variable it sets resolves in that step and every
later one. An error fails the step, which stops the scenario as any step
failure does. A run, and a plan's preflight, reject an unregistered action
before setup. sipmaid undoes nothing an action changed: that belongs to the
setup hook's teardown. Not in a benchmark.

```go
sipmaid.RegisterAction("pee.refer", referPolicy)
```

```
%% @action pee.refer {"enabled": false}
UAS->>DUT: REFER
DUT->>UAS: 403 Forbidden
```

`%% @wait DURATION` waits before the step below it, after its actions: an
idle gap with no call up, such as a DNS TTL running out after an action
changed the record. A Go duration above 0; the scenario's `@timeout` must
cover every wait, and a step's own `@timeout` starts after it. SIP that
arrives meanwhile is handled as at any other time: answered automatically
where an annotation says so, else left to the audit. Not in a benchmark.

```
%% @action dns.point {"name": "_sips._tcp.wxc.example", "to": "node2"}
%% @wait 10m
UAC->>DUT: INVITE
```

## Features

### Multi-dialog support

Test call transfers, conference scenarios, and any multi-leg flow with `@dialog`:

```
%% @dialog original
UAC->>DUT: INVITE
...
%% @dialog transfer
UAC->>DUT: REFER
```

A participant has one media stream, shared by its dialogs. An INVITE that
opens a new dialog once RTP runs (a transferee's INVITE reaching the
transfer target) moves that stream to the new dialog's remote address and
codec when its offer/answer completes, as a re-INVITE does; a media step
after it reads the new dialog's audio. A hold (`@sdp.direction`) on one
dialog does not carry into the new one, which negotiates sendrecv unless
its own step asks otherwise.

### Transfer (REFER + NOTIFY + REPLACES)

Blind and consultative transfers per RFC 5589. NOTIFY-driven subscription
state machine tracks transferee progress via `message/sipfrag`, covering
the transferor role:

```
%% @header Refer-To: <sip:c@target?Replaces=cid;to-tag=x;from-tag=y>
UAS->>UAC: REFER
UAC->>UAS: 202 Accepted
%% @header Subscription-State: active
%% @body.sipfrag 100 Trying
UAC->>UAS: NOTIFY
```

### Multipart bodies (NG911 location, RFC 5621 / RFC 6442)

Build a body from several parts, one `@body.part` per part in wire
order. `generated` marks the part filled with the endpoint's runtime SDP
(real RTP port and codecs); `file=` loads a fixture; `cid=` emits a
`Content-ID` for a `Geolocation` header to reference.

```
%% @header Geolocation: <cid:target123@atlanta.example.com>;inserted-by=endpoint
%% @body.part application/sdp generated
%% @body.part application/pidf+xml file=fixtures/pidf-lo.xml cid=target123@atlanta.example.com
UAC->>DUT: INVITE

DUT->>PSAP: INVITE
%% @assert.body.parts count 2
%% @assert.body.part application/sdp count 1
%% @assert.body.part application/pidf+xml contains civicAddress
%% @assert.body.part application/pidf+xml header Content-ID equals target123@atlanta.example.com
%% @assert.sdp.direction sendrecv
```

Parts are selected by content type, ignoring parameters and case.
`@assert.sdp.*` descends into the SDP part automatically and fails if a
body carries zero or more than one, so a DUT emitting a duplicate SDP
part is caught rather than silently half-checked. A multipart INVITE
carrying location typically exceeds the UDP MTU, so these scenarios run
over TCP or TLS (RFC 3261 §18.1.1).

### Reliable provisionals + UPDATE (PRACK / 100rel / RFC 3311)

`reliable100rel=true` on a participant advertises 100rel and lets it send
reliable 1xx, which PRACK confirms. UPDATE renegotiates SDP in a dialog
without a full re-INVITE. SDP O/A state machine per RFC 3264. `@reliable`
applies to the step above it:

```
UAS->>UAC: 183 Session Progress
%% @reliable
UAC->>UAS: PRACK
UAS->>UAC: 200 PRACK
UAC->>UAS: UPDATE
```

A `@reliable` 1xx goes out unreliable when the peer's INVITE did not
advertise 100rel (RFC 3262 §3). Add `@allow_illegal` to send it reliably
anyway (`tests/reliable-183-unsolicited.md`).

A PRACK carries the RAck of the last reliable 1xx received (RFC 3262
§7.2). `%% @header RAck: 99 1 INVITE` on the PRACK step sends that one
instead, to test the peer's 481 for an RAck it never sent.

### CANCEL and overlapping requests

A controlled UAS's 200 to a CANCEL is sent by sipgo, which also sends
the 487; the `UAS->>UAC: 200 OK` step passes once the CANCEL has arrived.
Assert on that 200 where it is received: toward a DUT the step fails if it
carries assertions, since there is no sent message to check. A CANCELed or rejected re-INVITE leaves the dialog
as it was (RFC 3261 §14.1). Each response step answers the request the
runner paired it with, so a re-INVITE or UPDATE sent while another
re-INVITE is open gets its own response, and an ACK step acknowledges the
INVITE whose final arrived last (`tests/reinvite-overlap.md`,
`tests/update-during-reinvite.md`, `tests/reinvite-cancel.md`).

### Delayed offer (RFC 3261 §13.2.1)

`@sdp.mode delayed` sends the request without a session description, so
the offer arrives in the peer's 2xx and the answer rides the ACK (RFC
6337 §2.1 pattern 2). `early` is the default and attaches the offer to
the request, as every other scenario does:

```
%% @sdp.mode delayed
UAC->>UAS: INVITE
UAS->>UAC: 200 OK
%% @assert.sdp.direction sendrecv
UAC->>UAS: ACK
```

`@sdp.mode none`, valid on an ACK only, withholds the description
outright. On the ACK of a delayed-offer call it leaves the 200's offer
unanswered (an RFC 3264 §4 breach, for testing how a DUT handles it): the
dialog logs `offer_unanswered` and no RTP arms
(`tests/delayed-offer-no-answer.md`). After a re-INVITE the session stays
as it was, and the next INVITE may offer again.
`@sdp.mode delayed` on that ACK does the same. Not supported from a
`media=webrtc` participant, whose handshake arms RTP on its own.

```
%% @sdp.mode none
UAC->>UAS: ACK
```

Either mode suppresses SDP *generation* only. An explicit `@body` or
file-backed SDP part is still applied, and offer/answer state follows the
description actually on the wire. SDP in an unreliable 18x is a preview
(RFC 6337 §3.1.1): it plays as early media but is neither offer nor
answer, so the 2xx after it still offers or answers. SDP in an ACK counts
only as the answer to an offer its own 2xx carried; an ACK sipmaid sends or receives with any
other SDP leaves offer/answer state alone, so an UPDATE's open offer is
not settled by it. Combining `delayed` or `none`
with `@body.part application/sdp generated` is rejected at validation.

To assert that a message carries no body at all (a DUT forwarding the
bodyless INVITE rather than converting the call to early offer), use an
empty expected value:

```
DUT->>UAS: INVITE
%% @assert.body.content equals
```

### Re-INVITE and media

A re-INVITE carrying SDP updates the running media, in either direction:
a new remote address, port or codec takes effect once this side holds
offer and answer (RFC 3264 §§5-6): on the 2xx answer when sipmaid sent the
re-INVITE, once its 2xx is sent when it received one. Until then, and when
the re-INVITE fails, media continues unchanged. Playback already running
switches codec on its next frame.

```
%% @sdp.codec PCMA
UAC->>UAS: INVITE
UAS->>UAC: 200 OK
UAC->>UAS: ACK
```

A bodyless re-INVITE (`@sdp.mode delayed`) works the same way with the
roles moved: the receiver's 2xx offers, and the sender's ACK answers. The
receiver switches when the ACK's answer arrives, the sender once it writes
the ACK. An ACK without the answer leaves both sides as they were.
Hold and resume follow the 2xx's offer (`tests/reinvite-delayed-offer.md`,
`e2e/tests/dut-reinvite-delayed-offer.md`).

```
%% @sdp.mode delayed
UAC->>UAS: INVITE
%% @sdp.codec PCMA
UAS->>UAC: 200 OK
UAC->>UAS: ACK
```

The update is skipped, and the re-INVITE is signaling only as before, when
the description on the wire is not one sipmaid generated for the media
session (an explicit `@body`, or `@sdp` edits other than `codec`), when
another re-INVITE is still open, and on WebRTC calls. An offer's
`@sdp.direction` reaches media; an answer's leaves a forked exchange
signaling only, and on a call that keeps its SDES key (below) settles like
the offer's. Without `@sdp.direction` an answer allows no more than its
offer, also one that reaches no media, such as an UPDATE in an early dialog
(`tests/update-early-direction.md`); with it, it is sent as asked.

A message repeated byte for byte, such as a 2xx a peer resends until the
ACK arrives, is logged as a retransmission and goes no further: it
reaches only a `@retransmit` step ([Retransmission](#retransmission)), and
the message audit skips it.

Each side gives the SDP it generates its own `o=` line (RFC 3264 §8): on
each dialog a session ID of its own, no other dialog's in the process nor
the peer's, and a version that goes one ahead only when the SDP differs
from the last one it sent on that dialog. A 200 OK that repeats its
`@sdp.preview` 183, or a re-offer or answer that changes nothing, keeps the
version (`tests/sdp-origin.md`). Two calls on `@dialog` are two sessions
(`tests/sdp-origin-dialogs.md`), and so are a UAS's branches of one INVITE
(`tests/sdp-origin-fork.md`). A branch of an INVITE this side sent keeps
that INVITE's session ID and starts from its version, the retry's after a
challenge, and then keeps its own (`tests/sdp-origin-fork-uac.md`,
`tests/sdp-origin-fork-retry.md`). A body from `@body` or `@body.file` keeps its
own `o=`, and the generated SDP it replaces is not sent and takes no version
(`tests/sdp-origin-replaced.md`).

### SDES keys across re-INVITEs

An SDES call keeps its `a=crypto` key for the life of the call, as
Microsoft Teams does. A re-INVITE that changes only direction, a hold or a
resume, is offered and answered with the call's key and settles without
touching media: sipmaid stops sending while the direction does not send
(`inactive`, `recvonly`), RTCP keeps flowing, and SRTCP stays under the
call's keys (`tests/media-srtp-hold.md`). A peer may change its own key in
its offer or answer: sipmaid checks what it sends under the new key, keeps
its own, and drops what still arrives under the old one. An answer that
changes the address or the codec in use cannot be followed on the kept key
and is reported by the next media step. A re-INVITE that changes media,
such as `@sdp.codec`, still re-keys.

A re-INVITE or answer without `@sdp.direction` keeps the direction this
side last asked for: a session refresh during a hold offers the hold again,
and an answer to a `sendrecv` re-offer stays on hold. A side the peer held
follows the peer's resume.

On any call, once a re-INVITE that reached media settles a direction that
does not send (`inactive` or `recvonly`), sipmaid sends no RTP until one
that does: diago drops `recvonly` writes itself but not `inactive` ones. A
signaling-only exchange (above) leaves sending as it was.

`%% @srtp.rekey true` in a test's header gives every re-INVITE a new key
instead, to exercise a DUT's re-key handling
(`tests/media-srtp-hold-rekey.md`). It needs an `srtp=sdes` participant.

### Session timer refreshes

`%% @session.refresh answer` in a test's header makes every controlled
participant answer a session timer refresh (RFC 4028) with a 200 OK that no
step scripts. A peer such as FreeSWITCH refreshes in-dialog every half
interval, often during a media step, which reads no signaling.

A refresh is a re-INVITE whose SDP offer repeats the `o=` session id and
version of the description the call last committed (RFC 3264 §8: the same
version is the same description), one with the same session id, a higher
version and the same media (session lines apart from `o=`, and the audio
section), or an UPDATE with no body, on a confirmed dialog whose Call-ID and
tags it carries, while no offer is open either way. The higher version is an
interop rule: a media anchor re-versions a body it forwards when its form
changes, though the media does not. So is the same media with an
`a=rtcp-mux` the committed description lacks, for a participant without
`rtcp_mux`: its answer declines it again (RFC 5761 §5.1.1). FreeSWITCH offers
it in a refresh after a re-INVITE it answered without it, such as a hold.
Anything else, a re-INVITE that holds or changes codec included, goes to the
scenario as before. The 200 is built as a scripted one is: its answer comes
from the call's media, a refresh during a hold answers on hold, and an SDES
call keeps its key. sipmaid does not support the timer extension, so the
200 carries no `Session-Expires` and the peer keeps refreshing (RFC 4028
§7.2).

The refresh, its 200 and its ACK reach no step, count toward no request
ordinal and are left out of the message audit. The report lists each one
answered (participant, method, CSeq, time); a 200 that failed to go out
fails the test. `%% @assert.refreshes count 2` (or `range >=1`) checks how many
were answered, after the message audit's quiet wait, so one late in the run
counts. Not in a benchmark (`tests/session-refresh.md`).

### OPTIONS probes

A DUT that probes its peers with OPTIONS keeps sending them for as long as
the run lasts. `%% @options.answer VALUE` in a test's header sets how every
controlled participant treats an out-of-dialog OPTIONS (no To tag) that no
step claims: a final status code (`200`, `503`, `408`) answers it with that
status and the code's reason phrase, and `none` receives it and sends
nothing, so the sender's transaction times out. A 2xx carries a Contact and
`Allow`, and `Supported` when the participant has option tags (RFC 3261
§11.2). `NAME=VALUE` limits it to one
participant, and several may be given:

```
%% @options.answer 200
%% @options.answer WXC1=none WXC2=503
```

On a step, the annotation applies from that step on, set before its actions
and `@wait`, so a node can stop answering mid-scenario. Without it, every
OPTIONS goes to the scenario, as before.

A step that scripts an OPTIONS to a participant claims the next one that
participant receives: a step waiting for an OPTIONS from a DUT, from when it
starts waiting until it ends, and an OPTIONS between two controlled
participants, from just before it is sent. Any OPTIONS takes the oldest
claim, an in-dialog one included; one arriving with no claim open is
answered by `@options.answer`. A probe that lands just before its step
starts waiting is answered, and the step takes the next one.

An answered OPTIONS and its reply reach no step, count toward no request
ordinal, are left out of the message audit and are no activity for its quiet
wait; `@assert.every OPTIONS ...` still reads the request. A functional
run's report lists each one (participant, CSeq, time, what was sent); a reply
that failed to go out fails the test, or the benchmark. `%% @assert.options [at=NAME] count N` (or `range >=N`,
`LO-HI`) checks how many were handled, for one participant or all, after
the audit's quiet wait (`tests/options-answer.md`). In a benchmark
`@options.answer` is allowed in the header only, and `@assert.options` not
at all.

### Retransmission

Every copy of a message on the wire is a line of its own, so the diagram
reads like the capture. `%% @retransmit [delay=D]` above a step makes it a
copy of its original: the nearest step above with the same sender,
receiver, dialog, `@branch`, and method or status. The copy repeats what
the original put on the wire byte for byte (same Via branch, CSeq, To-tag
and body), outside any transaction, so no dialog or offer/answer state
moves. Requests, responses, ACK and CANCEL all copy this way, over UDP
only (RFC 3261 §17.1.1.2), and a copy takes no `@header`, `@body`, `@sdp`
or `@reliable`. A controlled UAS's 200 to a CANCEL is its transaction
layer's, which repeats it for each CANCEL copy, so it has no copy line
(`tests/retransmit-cancel.md`). Not in a benchmark, as `@assert.copies`.

```
UAC->>DUT: INVITE
%% @retransmit delay=1ms
UAC->>DUT: INVITE
DUT-->>UAC: 100 Trying
DUT->>UAS: INVITE
%% @assert.copies 1
UAS->>DUT: 200 OK
%% @retransmit delay=500ms
UAS->>DUT: 200 OK
```

`delay=D` counts from when the original, or the copy before, went out, so
`500ms`, then `1s` on the next copy, is the T1 backoff of a 2xx sent until
its ACK (RFC 3261 §13.3.1.4, `tests/retransmit-2xx.md`). Without it the
copy goes out as soon as its step runs. The step ends once the copy is
written. A short delay races the far end's handling of the original, which
is what a real retransmission does; T1 (500ms) or more lets the original's
own retransmission timer fire first.

Sent by a controlled participant, a copy is written; received by one, the
step waits for a repeat of its kind and takes the oldest one no step took,
also one that arrived before the step began. A repeat no `@retransmit` step
takes is a retransmission of the transaction layer's own: logged, dropped,
and left out of the audit, so a DUT that repeats its 100 for a copy needs
no line for it. Copies are left out of the audit too; after the last step
the far end gets T1 (500ms) to react to the last copy before counting and
auditing.

`@assert.copies` proves what an arrow cannot: that nothing more arrived.
On a request it counts every arrival with the request's Via branch, CSeq
and method, the transaction layer's own retransmissions included: 2 with
nothing in between (`tests/reinvite-retransmit.md`), 1 when the DUT
absorbed the copy as a retransmission
(`e2e/tests/dut-reinvite-retransmit.md`).

On a response step it counts every arrival of that response: the same
Via branch, CSeq and method, status code and To-tag, and on a reliable 1xx
the same RSeq. That is how a test checks that a DUT relays each 2xx
retransmission while the ACK is withheld (RFC 3261 §13.3.1.4, RFC 6026),
where the far end's timers, not the scenario, set how many arrive. One
arriving after the client transaction ended is counted too. The count takes
`N`, `count N`, or `range >=N` / `range LO-HI` where the exact number depends
on the far end's timers. A forked 2xx from another branch (another To-tag)
is counted apart; two unreliable 1xx with one status and To-tag (a 183
without SDP, then one with) are not, since nothing but their content tells
them from a repeat.

The count is read when the scenario ends: after the last step, the copies'
settle and the message audit's quiet wait (100ms with nothing logged, 3s at
most), not when the step runs. A retransmission still to come is not
counted, so the scenario has to outlast the window it counts. A 2xx
retransmitted until the UAS gives up arrives 11 times over 64*T1 (32s), so
the steps after it wait that out: here the DUT ends the call it never saw
acknowledged, and the scenario's `@timeout` covers the wait.

```
UAC->>DUT: INVITE
DUT-->>UAC: 100 Trying
DUT->>UAS: INVITE
UAS->>DUT: 200 OK
DUT->>UAS: ACK
DUT->>UAC: 200 OK
%% @assert.copies range >=11

%% No ACK: the DUT retransmits the 200 for 64*T1, then hangs up.
%% @timeout 40s
DUT->>UAC: BYE
UAC->>DUT: 200 OK
DUT->>UAS: BYE
UAS->>DUT: 200 OK
```

The counted message reached its step, so it arrived at least once:
validation rejects `@assert.copies 0` (and `count 0`, `range 0-0`).

### Forking

Multi-target INVITE with multiple early dialogs (distinct To-tags),
per-branch response routing. Drives simultaneous-ring, delegate, and
group-pickup flows:

```
UAS->>UAC: 180 Ringing
%% @branch a
UAS->>UAC: 180 Ringing
%% @branch b
UAS->>UAC: 200 OK
%% @branch b
```

Each branch answers its own offers, and before it has any, its INVITE's; a
direction the INVITE asked for with `@sdp.direction` holds on every branch,
and one a branch asked for later on that branch only
(`tests/sdp-origin-fork-uac.md`).

### STIR/SHAKEN

Sign and verify the `Identity` header (RFC 8224) with ATIS-1000074
attestation. A participant with `stir_key`, `stir_cert` and
`stir_cert_url` signs the INVITEs it sends at `stir_attest` (A, B or C);
one with `stir_trust_anchors` verifies the INVITEs it receives, and
`@assert.identity.*` judges the result (`verified`, `attestation`,
`origid`, `spc`; `matches` is a glob). Signed identities must be E.164
numbers:

- The originating number is the first P-Asserted-Identity holding one,
  else From (ATIS-1000074); a verifier tries each P-Asserted-Identity
  number, then From.
- Claims are signed in canonical form (RFC 8224 §8.3, no `+`) with sorted
  keys (RFC 8225 §9), and a SHAKEN PASSporT carries an `origid`. A verifier
  accepts either number form, and rejects a SHAKEN PASSporT whose `attest`
  is not A, B or C or whose `origid` is not a UUID.
- `stir_cert` may hold the leaf then its intermediates; the verifier
  checks the leaf through the intermediates served with it. A cert URL is
  fetched over `https` on port 443 or 8443, with no redirects, and cached
  per its `Cache-Control` (24 hours without one), never past the leaf's
  expiry. STIR defines no extended key usage, and none is required.
- A SHAKEN PASSporT verifies only from a leaf whose TNAuthList (RFC 8226)
  names exactly one service provider code, upper-case letters and digits,
  and no TN or range (ATIS-1000080). `@assert.identity.spc` checks it. A
  CA in the chain with a TNAuthList must list that SPC (RFC 8226 §9).
- The SHAKEN leaf must also meet the ATIS-1000080 profile: Key Usage with
  `digitalSignature`, a CRL distribution point, one Certificate Policies
  OID under the SHAKEN arc `2.16.840.1.114569.1.1`, and `SHAKEN <SPC>` in
  its CN.
- Revocation (ATIS-1000074): the CRL at the leaf's distribution point is
  fetched under the cert URL rules and cached until its `nextUpdate`. It
  must be signed by a cert of the chain or of `stir_trust_anchors` (add the
  STI-PA's CRL signer there), be current, and list neither the leaf nor an
  intermediate. A CRL that cannot be fetched fails verification, as does
  one that proves nothing about the cert: a delta CRL, or a CRL or
  distribution point limited to some revocation reasons (RFC 5280 §5.2).
- The STIR settings take `{var}` from a setup hook.

```
%% @participant.UAC bind=127.0.0.1:15060 stir_key=certs/sp.key stir_cert=certs/sp.pem stir_cert_url=https://certs.example.com/sp.pem stir_attest=A
%% @participant.UAS bind=127.0.0.1:15062 stir_trust_anchors=certs/ca.pem
participant UAC
participant UAS
%% @header From-User: +15551234567
%% @header To-User: +18005551234
UAC->>UAS: INVITE
%% @assert.identity.verified equals true
%% @assert.identity.attestation equals A
%% @assert.identity.spc equals 709J
```

### From identity and anonymous calls

Three pseudo-headers shape the From of the request that opens a dialog. They
are read by sipmaid and never sent as headers. The Request-URI and To still
address the target.

| Pseudo-header | Sets | Default |
|---|---|---|
| `From-User` | URI user | participant name |
| `From-Host` | URI host, or `host:port` | advertised address, or the participant's `domain=` |
| `From-Display` | display name; empty drops it | participant name |

The dialog keeps the From it sent on its INVITE, and every later request from
that side (BYE, re-INVITE) reuses it (RFC 3261 §12.2.1.1). On the side that
accepted the INVITE, its local URI is the INVITE's To (§12.1.1), which its own
BYE or re-INVITE carries as From. In the same way, To on every in-dialog
request is the dialog's remote URI, and STIR signs both as they appear on the
wire. These pseudo-headers, and `To-User`, on a later step in the same dialog
are ignored. `From-Host` must parse as a host or `host:port`.

An anonymous caller (RFC 3323, RFC 3325), with the real identity asserted:

```
%% @header From-User: anonymous
%% @header From-Host: anonymous.invalid
%% @header From-Display: Anonymous
%% @header P-Asserted-Identity: <sip:+15551234567@carrier.example>
%% @header Privacy: id
UAC->>DUT: INVITE
DUT->>UAS: INVITE
%% @assert.header From contains anonymous@anonymous.invalid
%% @assert.header Privacy contains id
%% @assert.ruri equals sip:+18005551234@127.0.0.1:15062
```

`@assert.ruri` checks the Request-URI of the step's request, with the header
operators: the receiver's when it is controlled, otherwise the sender's. The
anonymity hides the From; the Request-URI still addresses the target.

`@assert.reason` checks the reason phrase of the step's response, with
`equals`, `contains`, `matches` or `format`: the receiver's when it is
controlled, otherwise the sender's. A controlled endpoint sends the phrase its
step names (`UAS->>DUT: 603 Network Blocked`), or the standard one when the
step gives only the code.

```
DUT->>UAC: 603 Network Blocked
%% @assert.reason equals Network Blocked
```

### Assertion framework

Assert on SIP headers, SDP attributes, TLS transport, and media streams:

```
%% @assert.header Contact contains example.com
%% @assert.sdp.crypto AES_CM_128_HMAC_SHA1_80
%% @assert.tls.version range >=1.2
%% @assert.media UAC bidirectional ssrc_stable rtcp_present
```

The first word is the operator when it names one (`present`, `absent`,
`equals`, `contains`, `matches`, `format`, `range`, `count`, `stable`);
otherwise the whole value is compared with `equals`, as in
`@assert.sdp.direction sendrecv`. `excludes` is an operator only after a
header name, and `same` and `next` only in `@assert.sdp.origin`. `validate` rejects an operator the
subject does not take (rule `assert_operator`), so a misspelled one such as
`not_contains` fails before the run.

`@assert.sdp.crypto format rfc4568` checks every `a=crypto` line (RFC 4568
§9.2): a numeric tag, a registered suite, and `inline:` keys in padded base64
of that suite's key‖salt length, each with an optional lifetime and MKI.
`format rfc4568 lifetime` also requires a lifetime on every key. No
`a=crypto` line fails.

`@assert.sdp.media stable` checks that a re-offer or re-answer keeps the
session's media where it was: the audio section's connection address (its own
`c=` line, or the session's) and its `m=` port equal those of the SDP the
same sender last sent the same receiver on the dialog. A peer that does not
support media retargeting, as Microsoft's SIP proxy, needs this of every
re-INVITE after the first. The first SDP in that direction has nothing to
compare with and fails; a message without a body, or an error response,
leaves the comparison where it was.

```
DUT->>TEAMS: INVITE
%% @assert.sdp.direction equals sendrecv
%% @assert.sdp.media stable
```

`@assert.sdp.origin same` and `@assert.sdp.origin next` check the `o=` line
against the SDP the same sender last sent the same receiver on the dialog
(RFC 3264 §8). Every field but the version is equal. `same` expects the same
version, as an SDP sent again unchanged carries: a 200 OK that repeats the SDP
of its 183, or the answer to a re-offer that changes nothing. `next` expects
the version one higher, as a changed SDP carries: the answer to a hold or a
resume. Neither takes a value, and neither compares the rest of the body.
The first SDP in that direction has nothing to compare with and fails; a
message without a body, or an error response, leaves the comparison where it
was. The comparison sees only the messages
that steps script: a refresh that `@session.refresh answer` answers is not
one, so a check after a refresh compares with the SDP before it. Forked
early dialogs (`@branch`) on one dialog share one comparison per direction.

```
%% @sdp.direction sendonly
UAC->>DUT: INVITE
DUT->>UAS: INVITE
UAS->>DUT: 200 OK
DUT->>UAC: 200 OK
%% @assert.sdp.origin next
```

Header names match in any case. A list header (Via, Route, Record-Route,
Contact, History-Info, …) that appears more than once, in separate rows or
as a comma list, reads as one value joined by `, ` in message order (RFC
3261 §7.3.1); any other header's repeated rows join with a newline. `count`
gives the number of values, counting rows for a non-list header:

```
%% @assert.header Record-Route count 2
%% @assert.header Via count 1
```

`excludes TOKEN` passes when no value of the header, its parameters dropped,
is `TOKEN`, compared exactly; a missing header passes. It takes one token.
`absent` checks the whole header is missing.

```
%% @assert.header Supported excludes 100rel
%% @assert.header Allow-Events excludes refer
```

A header subject can name one value and a part of it, `NAME[SEL].PART`.
`SEL` is an index from 1 or `*` for every value (default 1); `PART` is
`uri`, `scheme`, `user`, `host`, `port`, `hosttype` (`fqdn`, `ipv4`,
`ipv6`), `display`, `param.NAME` (header parameter) or `uriparam.NAME` (URI
parameter). A part the value omits counts as absent. `[*]` passes when
every value does, and on a header with none. A header name containing a dot
takes a selector: `X-A.B[1]`, and `X-A.B[*] count N` counts it.
`@assert.ruri.PART` reads the Request-URI the same way. A value can name a
part of the same message as `{msg.NAME[SEL].PART}`:

```
%% @assert.header Contact.host equals sbc.example.com
%% @assert.header Record-Route[*].host equals {msg.Contact.host}
%% @assert.header History-Info[2].param.index equals 1.1
%% @assert.ruri.user format ^\+1[0-9]{10}$
%% @assert.ruri.uriparam.user equals phone
```

An assertion annotation the parser cannot read, or one written before the
first step, fails `validate` (rule `assert_unplaced`).

`@assert.every [at=PARTICIPANT] FILTER header|ruri[.PART] ...` checks a rule
on every message a controlled participant (or `at=` one) received that the
filter matches, not only annotated steps. `FILTER` is a comma list, any
term matching: a method (requests of it), a status code, a class (`2xx`),
`requests` or `responses`. No matching message fails the rule, so require
OPTIONS and INVITE with a rule each. `{msg.…}` resolves per message.

```
%% @assert.every INVITE header X-MS-SBC format ^46Labs/HCVoice/
%% @assert.every OPTIONS header X-MS-SBC format ^46Labs/HCVoice/
%% @assert.every requests,responses header Contact[*].host equals {sbc_domain}
%% @assert.every at=TEAMS INVITE ruri.user format ^\+[1-9]
```

### Media collectors

Per-participant RTP/RTCP observation during media phases:
- SSRC stability, packet counts, bidirectional audio energy
- RTCP per-type counters (SR / RR / SDES / BYE / PLI / FIR / NACK)
  with per-source-SSRC tracking for cross-leg passthrough analysis
- Comfort noise (PT 13, or a negotiated dynamic type), clipping detection
- Audio playback, recording, and cross-correlation comparison

### Benchmark mode

High-throughput parallel load testing with CPS rate control:

```
%% @cps 500
%% @concurrency 200
%% @duration 5m
%% @from random +1NXXNXXXXXX
%% @to file numbers/destinations.csv
%% @pass.threshold 95
```

A test with `@cps`, `@concurrency`, `@calls`, `@duration`,
`@pass.threshold`, `@tier` or `@media.sample` runs as a benchmark. `@cps`,
`@concurrency`, `@from` and `@to` are required (a ramp's tiers carry their
own rate). The run stops at `@duration` or after `@calls` calls, whichever
comes first, and needs one of them. It passes when at least
`@pass.threshold` percent of its calls passed (a number up to 100; unset
or 0 means 95).

`@from` and `@to` set each call's `{from}` and `{to}`. `random <pattern>`
expands `N` to 2-9, `P` to 1-9 and `X` to 0-9; digits and `+` are kept
as written, and any other character is rejected. `file <path>` takes one number per line, in order, wrapping at
the end.

Produces markdown reports with latency percentiles, failure categories, and media sampling results.

`%% @media.sample <percent>` sets the share of calls that run their media
steps with real RTP, 1% by default; 0 samples none. The other calls keep each
media step's hold and send no SDP. A scenario with no media step samples none.

Each server participant runs its side of every call it answers, judged
against the same threshold and reported in its own section, since no server
call is matched to a client call. A call's latency is its steps: the message
audit after them runs off the clock, and the call frees its concurrency slot
once its dialogs end. Media on a sampled call is diagnostic: a failed media
step is counted as a failed sample, and the signaling after it still runs and
is judged. Checks that compare two legs (`rtcp_passthrough`,
`rtcp_terminated`, `onset`) are rejected, as each participant runs in its own
role, and so is `@sdp.mode delayed` on the initial INVITE: an unsampled call's
INVITE carries no SDP, so the server role tells a sampled call by its offer.

#### Ramps

`@tier` lines replace the single run with a ramp: each tier is its own run
at its own load, in file order, 5 s apart, stopping at the first that fails.

```
%% @tier cps=100 concurrency=50 duration=30s
%% @tier cps=500 concurrency=200 duration=30s
%% @tier cps=1000 duration=30s
```

`cps` and `duration` are required; `concurrency` defaults to `cps`. A tier
passes when it meets `@pass.threshold` and completed at least 90% of
`cps` x `duration` calls; below that the host could not generate the load.
`--duration` replaces every tier's duration and `@duration` does not; a tier
ignores `@calls`. The report has one row per tier run.

#### Rate and host limits

Calls start at the configured rate, at most 10 ms of them at once. Each
SIP UDP listener asks the kernel for an 8 MiB receive buffer, which Linux
caps at `net.core.rmem_max`; sipmaid warns once when it got less. On one
16-core host, UAC and UAS in one process on loopback with a 3 s hold, 10,000
CPS (about 30,000 concurrent calls) passes with no UDP drops at
`rmem_max` 4 MiB. For higher rates raise it:

```bash
sudo sysctl -w net.core.rmem_max=16777216
```

### TLS assertions

Verify TLS version, cipher suite, and SNI on both client and server paths:

```
%% @assert.tls.version range >=1.2
%% @assert.tls.cipher contains AES_256
%% @assert.tls.sni equals sbc.example.com
%% @assert.tls.cert_valid_for equals {msg.Contact.host}
%% @assert.tls.cert_names contains sbc.example.com
%% @assert.tls.cert_names excludes other.example.com
```

`cert_valid_for` passes when the host matches a DNS SAN or the CN of the
peer's certificate, a wildcard covering one label (RFC 6125); an IP host
fails. `cert_names` lists the CN and DNS SANs: `contains` passes when a
name is among them, `excludes` when it is not, both in any case. A TLS assertion reads the
connection the step's message arrived on: one the peer dialed (sipmaid's
server asks for the client's certificate) or the one this endpoint dialed.

### SIP over WebSocket

`transport=wss` makes an endpoint a browser-style client (RFC 7118): Via
`WSS`, Contact `;transport=ws`, subprotocol `sip`, and the same TLS state
capture as `transport=tls`, so `@assert.tls.*` applies. `origin=` sets the
HTTP Origin on the upgrade request, which a proxy such as OpenSIPS
`proto_wss` can require; it is accepted on `wss` only. Every endpoint also
listens, so a proxy may open a new connection back for in-dialog requests.
`transport=ws` is the plain variant.

```
%% @participant.UAC bind=127.0.0.1:15064 transport=wss tls_insecure=true origin=https://portal.test
%% @participant.DUT type=passthrough target=127.0.0.1:5063 transport=wss
```

### Domain and digest credentials

`domain=` makes the endpoint address its out-of-dialog requests to a SIP
domain the way a registered softphone does: the R-URI, From and To hosts are
the domain and the wire destination stays the target, so the domain need not
resolve. `auth_user=` (default: the participant name) and `auth_pass=` answer
a 401 or 407 digest challenge. The challenge and the retry are scripted
steps, so the diagram shows what the proxy does with each request:

```
%% @participant.UAC bind=127.0.0.1:15064 transport=wss domain=sipmaid-dut auth_user=alice auth_pass=secret

UAC->>DUT: REGISTER
DUT-->>UAC: 401 Unauthorized
UAC->>DUT: REGISTER
DUT-->>UAC: 200 OK

UAC->>DUT: INVITE
DUT-->>UAC: 407 Proxy Authentication Required
UAC->>DUT: ACK
UAC->>DUT: INVITE
```

The request after a challenge carries `Authorization` or
`Proxy-Authorization` computed from it (RFC 2617, qop auth); each nonce is
answered once, and a step that sets the header itself through `@header` is
sent as written. A UAS that challenges an INVITE voids its offer (RFC 3264
§5.6), so it answers the retry's (`tests/offer-retry-after-challenge.md`). REGISTER puts no user in the R-URI and the credential user
in From and To (`From-User` / `To-User` override it); `Expires` goes through
`@header`.

### WebRTC media

`media=webrtc` gives an endpoint browser-style media: one UDP socket, ICE
host candidates (RFC 8445), DTLS-SRTP with a self-signed certificate
(RFC 5763), RTP and RTCP multiplexed (RFC 5761), one bundled audio section.
The offer is `UDP/TLS/RTP/SAVPF` with `a=setup:actpass`; an answer is
`active`. The peer must answer with ICE credentials, a candidate, a SHA-256
fingerprint, `a=setup` and `a=rtcp-mux`, or the call records an error.
A `@media` step waits for the handshake on each of its endpoints before it
plays, records, echoes or asserts, bounded by the step timeout, so a media
step right after the ACK works. `advertise_media` becomes the candidate
address, on a wildcard bind too.

```
%% @participant.UAC bind=127.0.0.1:15060 transport=udp media=webrtc

%% @assert.media UAC srtp=dtls
%% @assert.media UAC ice=connected
```

`srtp=dtls` passes when the DTLS-SRTP handshake completed on this endpoint
(not when the SDP merely carries a fingerprint); `ice=connected` when a
candidate pair was selected. Both also fail with the recorded reason when
ICE, DTLS or the peer's description failed. The peer certificate's
fingerprint is not yet checked against the SDP; that waits on an upstream
diago change. `media=webrtc` and `srtp=` are exclusive, and benchmark runs
do not support it.

`video=recvonly` adds to the offer the second section a browser with a video
transceiver and no camera sends: `m=video` on the audio port, VP8, recvonly,
bundled with the audio and carrying the same ICE and DTLS attributes. No
video flows; the far end is expected to decline it, which
`@assert.sdp.video declined` checks (an `m=video` line with port 0;
`present` and `absent` also work). It needs `media=webrtc` and a stream
transport (`tls`, `ws`, `wss`): the section repeats the ICE candidates, and
over UDP the INVITE can pass sipgo's size limit. It applies to offers only.
Any endpoint that receives an offer with sections beside the audio answers
each with port 0 at the same position, as RFC 3264 requires. `media=`,
`codec=` and `video=` accept `{var}` placeholders; a resolved value is
validated again before the endpoints start, and a placeholder no setup
variable resolved fails the scenario there.

```
%% @participant.UAC bind=127.0.0.1:15064 transport=wss media=webrtc video=recvonly

DUT->>UAC: 200 OK
%% @assert.sdp.video declined
```

### RTCP multiplexing

`rtcp_mux=true` multiplexes RTCP with RTP on a plain RTP call (RFC 5761).
The endpoint binds RTP on port P and RTCP on P+1 and reads RTCP from both.
Its offers carry `a=rtcp-mux`, and its answers carry it when the offer did.
While the committed remote description carries `a=rtcp-mux`, RTCP goes out
on P to the peer's RTP port; otherwise it goes out on P+1 as usual. A
re-INVITE that moves media (see Re-INVITE and media) moves the mux with it.

```
%% @participant.UAC bind=127.0.0.1:15060 transport=udp rtcp_mux=true
...
%% @assert.media both rtcp_mux
```

`@assert.media X rtcp_mux` passes when both negotiated descriptions carry
`a=rtcp-mux` and RTCP from the peer arrived on X's RTP port during the call;
it needs `rtcp_mux=true` on X. diago reports RTCP every 5 seconds, so the
media step has to run longer than that. `rtcp_mux_negotiated` checks the
SDP only, and `@sdp.rtcp-mux true` edits the SDP without changing the
transport. `rtcp=off` sends no RTCP at all, for the trunk that omits it in
cert 11367: the peer's `rtcp_absent` holds, and RTCP the peer still
receives came from the DUT. `validate` rejects `rtcp_mux=true` with `media=webrtc`, which
multiplexes already, and with `@sdp.rtcp-mux false` from that participant.

### ICE on plain RTP

`ice=true` with `rtcp_mux=true` runs a full ICE agent (RFC 8445) on a plain
RTP call: the offer or answer keeps its `RTP/AVP` profile and adds
`a=ice-ufrag`, `a=ice-pwd` and host candidates beside `a=rtcp-mux`, and RTP
and RTCP flow over the selected pair, one component. The agent controls when
it offers, and against an `a=ice-lite` peer whichever side offered (RFC 8445
§6.1.1); otherwise it is controlled. RTP starts once ICE connects; there is
no DTLS. A delayed offer works either way: the side that offers in its 2xx
starts its agent from the ACK's answer. A re-INVITE, a hold included, goes
through the media exchange, repeats the credentials and keeps the pair. A peer that
restarts ICE (another ufrag) or drops it in a later description fails the
call with that reason.

```
%% @participant.UAC bind=127.0.0.1:15060 transport=udp ice=true rtcp_mux=true
UAC->>DUT: INVITE
DUT->>UAC: 200 OK
%% @assert.sdp.ice-lite present
%% @assert.sdp.candidate present
...
%% @assert.media UAC ice=connected
```

`validate` rejects `ice=true` without `rtcp_mux=true`, with `media=webrtc`
(which runs ICE itself), with `srtp`, in a benchmark, and with `@sdp.mode
none` (or `delayed` on an ACK) from that participant, which leaves the peer
without its answer. The RTP-tracking checks
(`rtp_continuous`, `ssrc_constant`, `rtp_max_gap`, `rtp_absent`) do not run on its leg.
`@assert.sdp.ice-lite present|absent` reads `a=ice-lite` at session or media
level, beside the `ice-ufrag`, `ice-pwd` and `candidate` subjects.

### Comfort noise

`cn=true` offers RFC 3389 comfort noise: PT 13 with `a=rtpmap:13 CN/8000`,
after the audio codecs and before telephone-event. An answer carries CN
only when the offer did, on the offer's payload type (13, or a dynamic
`CN/8000`) and at the offer's place in the format list, so a peer that
re-offers in the answer's order re-offers what it offered. CN is added to the description after diago renders it and is
never one of diago's codecs, so it is not picked as the audio codec.
`@sdp.codec` keeps CN only when it names it.

`%% @media.send_cn true` makes controlled participants send CN every 100ms
while not playing audio, once CN is negotiated on the call, on the
negotiated payload type; `send_cn=true` on a participant does it for that
one only, a silent side beside a talking one. `validate` requires `cn=true`
on each participant that sends CN.
`cn_generated` passes when the participant sent CN in the step,
`cn_present` when it received some (`tests/media-cn.md`,
`e2e/tests/dut-comfort-noise.md`). `cn_in_speech_absent` fails on a CN
packet that took an audio frame's slot: audio one sequence number before
and after it, each one frame step from it in timestamp, whether or not the
one after is marked. The frame step is the timestamp step between two
consecutive audio packets of the stream. CN in a pause longer than one
frame moves the next timestamp further and passes
(`tests/media-cn-in-speech.md`); one CN in a one-frame pause counts, as it
cannot be told from a filled frame.
Packets are matched by sequence number, so reordering does not hide one,
and only audio on a negotiated audio payload type counts.

```
%% @participant.UAC bind=127.0.0.1:15060 transport=udp cn=true
%% @participant.UAS bind=127.0.0.1:15062 transport=udp cn=true
%% @media.send_cn true
...
%% @assert.media both cn_present
```

### Codecs, Opus and DTMF

`codec=pcmu|pcma|opus|g722` narrows what a participant offers to that codec plus
`telephone-event`; without it the offer is diago's default list (PCMU,
PCMA, telephone-event). A participant offered an INVITE with none of its
audio codecs (`telephone-event` and CN alone do not count) cannot answer
it: a scripted response that would carry the answer, a 2xx or a reliable
1xx, fails its step and is not sent (`@allow_illegal` sends it). Script
`488 Not Acceptable Here`, as a peer would answer (RFC 3264 §6.1). An
offered codec matches one of the participant's by name, clock rate and
channels; a dynamic one is answered on the offer's payload type, so opus
offered on 102 is answered on 102 though diago's own is 96.
Playback follows the negotiated codec: a WAV is encoded to PCMU, PCMA or
G.722 as negotiated, and an Opus endpoint plays a pre-encoded Ogg Opus file once (`@media.play UAC=audio/tone-1khz.opus`,
each packet paced by its own duration, payload type from the answer;
`@media.playCount` repeats it). A WAV on an Opus call or an Opus file on
a G.711 call is refused. What arrives as Opus is counted, not decoded: on
that leg only packet-based checks such as `ssrc_stable` apply, and a
`@media.verify` on it fails: validation rejects one on a `codec=opus`
participant. The far end's G.711 recording is compared with the WAV
rendition beside the Opus file (`audio/tone-1khz.wav`), so the tone still
has to arrive.

G.722 (`codec=g722`, static payload type 9, `G722/8000`) is coded at 64
kbit/s from and to 8 kHz, the lower sub-band only; a 16 kHz decoder reads
the stream at the level it was coded. G.722 is ADPCM, so encoder and
decoder carry state from one frame to the next: a call keeps one encoder
for everything it sends, across plays and media steps, and one decoder per
received stream from its first packet, whether a step is watching or not.
Every check and recording that reads G.711 audio reads G.722 the same way.
A sender that restarts its encoder mid-stream, as a B2BUA can when a call
moves from early media to the bridge, reaches the far end's decoder at the
wrong level for a few frames, and `no_clipping` in the step's first 200 ms
catches the jump.

`@media.dtmf <participant>=<digits>` sends the digits as RFC 4733
telephone-events after that side's playback (five updates and three end
packets per digit, a 100 ms event over 160 ms of packets, on the audio
SSRC, with the payload type the peer announced for `telephone-event/8000`;
a peer that announced none makes the step fail). The receiving side asserts
them with the `dtmf=<digits>` property, which compares the completed events
(end packet seen) as a digit string in order and needs no `@media.verify`:
the asserting side records on its own to read the stream. After the digits
go out the step waits, up to five seconds, for every asserted string to
arrive before it stops recording: a relay that regenerates the events
(FreeSWITCH paces each digit over about a quarter second) is still
delivering after the sender is done.

```
%% @media sendrecv 4s
%% @media.play UAC=audio/tone-440.wav
%% @media.play UAS=audio/tone-880.wav
%% @media.dtmf UAC=1234*#
%% @media.verify both
%% @assert.media UAS dtmf=1234*#
```

With per-side `@media.play` files, `@media.verify both` compares each
side's recording with the tone the other side played (best cross-correlation
over a half-second lag window, so packet loss and start offsets do not
score a tone by its phase). The comparison follows frame slips: a B2BUA that
drops or repeats a whole 20 ms frame and keeps its RTP timestamps contiguous
leaves the recorder no gap to fill, and each frame of the recording is
matched where it copies the reference, the lag of the frame before or whole
frames either side. A dropped frame then counts as 20 ms of missing audio,
not as a phase shift of everything after it. A recording covers only the RTP that arrived
during the step, and RTP after the tone (a DUT's comfort noise) does not
lower the score; one shorter than 80% of the tone does. Playing a different
tone per side, as above, is what proves the DUT bridged the legs rather
than looping each one back.

Every side a verify records needs something to compare with: its peer's
`@media.play` file, or, when the audio comes from a DUT (an IVR prompt),
`@media.expect <participant>=<file>`, which wins over a peer's play. A
verify with nothing to compare, or that records no controlled side, fails
validation:

```
%% @media sendrecv 3s
%% @media.expect UAC=audio/reference.wav
%% @media.verify uac
Note over UAC: The application's greeting
```

`@media.playCount N` plays the file N times within the step's duration plus
half a second; a play the window closes on is cut, and none starts after it.
Frames keep a 20 ms schedule from the play's start: frames due while
sipmaid was stalled go out as soon as it runs, so a stall delays no later play.
`@media.playGap` sets the pause between them, a second by default; no RTP
flows in it, and each play after a pause starts a talkspurt (marker bit).
`@media.playGap 0s` plays them back to back as one stream, as a phone keeps
sending, muted or not. Verify finds each play in the recording on its own,
near where the previous one ended, and scores it by its lowest 250 ms block,
following frame slips as above, so the pause between repeats cannot drift a
tone's phase and a play that is partly silent or wrong fails; the step scores
its lowest play. Recording runs a second past the last frame sent, so a last
play that the path or the far end's buffering delays still lands in it.

`@media.playBurst N` holds the first N frames of each talkspurt until the
last of them is due, then sends them back to back, marker on the first, each
with the RTP timestamp and sequence number it has when paced, as network
jitter delivers them. The frames after keep the 20 ms cadence. It needs
`@media.play`, `@media.playCount` 2 or more and a `@media.playGap` above
`0s`, and applies to G.711 WAV plays only: validation rejects it on an Opus
file.

`@media.playLate N` sends every Nth frame of a play one frame late, back to
back before the frame after it, with the RTP timestamp and sequence number
it has when paced, as a packet one ptime late arrives. Frames are counted
from the start of each talkspurt, whose first frame is never held. The other
frames keep the 20 ms cadence, and a late frame moves no later play. N is 2
or more (0 sends none late); it needs `@media.play` and applies to G.711 WAV
plays only.

`@media.hold <participant>` keeps the participant's stream going after its
play on this step, through the signaling that follows, as a carrier's early
media runs on into the answered call: the file again from its start,
looping, a frame every 20 ms. Its next play continues the stream (one SSRC,
the next sequence number, the timestamp 160 on, no marker bit). Its next
DTMF, a BYE or CANCEL either way, a final error response to the initial
INVITE either way, a re-INVITE that moves the stream, or the end of the call
stops it, and no hold starts after one until the next initial INVITE. The
held participant must play a WAV on the step.
With `@media.playCount` and a gap, the hold follows the last repeat the
step's window allows: one it cuts holds from where it stopped, and a window
that closes in a gap leaves the rest of the gap to comfort noise and holds
from where the next repeat would have started, as a talkspurt. When two sends
follow a hold at once, the first goes on from it and the second starts a
talkspurt. Without it a participant sends nothing between media steps, and
its next play starts a talkspurt. G.711 and G.722 WAV only.

```
%% @media sendrecv 2s
%% @media.play UAS=audio/tone-440.wav
%% @media.hold UAS
Note over UAC,UAS: Early media

UAS->>UAC: 200 OK
UAC->>UAS: ACK

%% @media sendrecv 2s
%% @media.play UAS=audio/tone-440.wav
Note over UAC,UAS: After the answer
```

`clock_skew=<ppm>ppm` on a participant runs its send clock that far from
true: `clock_skew=-1000ppm` sends a frame every 20.02 ms, as a sender whose
clock runs 0.1% slow, and a positive value sends faster. Each frame still
advances the RTP timestamp 20 ms, so a receiver reading on its own 20 ms
clock finds the packets arriving later (or earlier) against it, by one ptime
every 20 s at 1000 ppm. The pauses between plays are not skewed. Within
±50000 ppm; it applies to G.711 and G.722 WAV plays only.

A verify passes at a score of 0.7. `@media.verifyMin X` sets that minimum
for the step, above 0 and at most 1, and needs `@media.verify`:

```
%% @media sendrecv 10s
%% @media.play UAC=audio/reference.wav
%% @media.playCount 4
%% @media.playGap 500ms
%% @media.playBurst 3
%% @media.verify uas
%% @media.verifyMin 0.97
```

## Test syntax

### Test-level annotations

| Keyword | Example | Description |
|---------|---------|-------------|
| `@name` | `basic-call` | Test identifier |
| `@description` | `A basic call` | Human-readable description |
| `@tags` | `smoke, media` | Comma-separated, for `--tags` filtering |
| `@timeout` | `30s` | Overall test deadline |
| `@participant.<name>` | `bind=10.0.0.2:5060 transport=tls` | Endpoint config (see below) |
| `@media.codec` | `PCMU` | Default codec |
| `@srtp.rekey` | `true` | New SDES key on every re-INVITE (default: keep the call's key) |
| `@media.send_cn` | `true` | Send comfort noise in silence once negotiated (needs `cn=true`); `send_cn=true` on a participant for one only |
| `@session.refresh` | `answer` | Answer session timer refreshes without a step |
| `@assert.refreshes` | `count 2`, `range >=1` | Number of refreshes answered without a step (`range` is `>=N` or `LO-HI`); judged once the audit's quiet wait ends |
| `@options.answer` | `200`, `none`, `WXC1=503` | Answer out-of-dialog OPTIONS no step claims, for every controlled participant or `NAME=` one |
| `@assert.options` | `count 2`, `at=WXC1 range >=3` | Number of OPTIONS `@options.answer` handled, for all or one participant; judged once the audit's quiet wait ends |
| `@setup.run` | `provisioning.CreateTrunk` | Go setup hook |
| `@setup.params` | `{"trunk": "a"}` | JSON passed to the setup hook |
| `@teardown.run` | `provisioning.DeleteTrunk` | Go teardown hook (default: the setup hook's `Teardown`) |
| `@teardown.params` | `{"trunk": "a"}` | JSON passed to a teardown hook that implements `setup.FuncWithTeardownParams` |
| `@capture` | `none` | `none` turns off a functional run's per-endpoint pcaps, written to `results/<name>/<participant>.pcap` by default (needs `@name`; UDP SIP and plain RTP/RTCP only) |
| `@cps` | `500` | Benchmark: calls started per second |
| `@concurrency` | `200` | Benchmark: calls in flight at most |
| `@calls` | `10000` | Benchmark: stop after this many calls |
| `@duration` | `5m` | Benchmark: stop after this long |
| `@pass.threshold` | `95` | Benchmark: percent of calls that must pass (default 95) |
| `@tier` | `cps=100 concurrency=50 duration=30s` | Benchmark ramp tier, one per line |
| `@from`, `@to` | `random +1NXXNXXXXXX`, `file numbers.csv` | Benchmark: each call's `{from}` and `{to}` |
| `@media.sample` | `1` | Benchmark: percent of calls that run media (default 1) |

### Bind and advertised addresses

`bind=` is the address the socket binds. Behind 1:1 NAT the endpoint cannot
bind the address peers must reach it on, so two attributes override what goes
on the wire:

| Attribute | Value | Drives |
|-----------|-------|--------|
| `bind` | `host:port` | The socket. The default for both attributes below |
| `advertise_sip` | `host[:port]` | Via, Contact, From, and the TLS certificate SAN. Port defaults to the bind port |
| `advertise_media` | `ip` | The SDP `c=` and `o=` lines. Defaults to the `advertise_sip` host when that is an address, so media follows signaling |

```
%% @participant.UAC bind=10.0.1.7:15060 advertise_sip=52.1.2.3 advertise_media=52.1.2.3
```

An EC2 Elastic IP is the usual case: bind the private address, advertise the
public one. Setting `advertise_sip` alone is enough when it is an address:
media follows it, because an endpoint whose signaling is reached at a public
address is behind NAT for media too. Set `advertise_media` only to send media
somewhere else, or when `advertise_sip` is a hostname, which cannot go in a
connection line and is refused without it rather than quietly leaving media
on the bind address.

A wildcard bind is the other case: `bind=0.0.0.0:5060` reaches every
interface but names none, so `advertise_sip` is **required** with it.
Validation and startup both refuse a wildcard bind that advertises nothing
rather than put `0.0.0.0` in a Contact. `advertise_media` then defaults to the
advertised SIP host.

All three accept `{var}` placeholders, resolved from `--var`, a plan's
variables or a setup hook's, so the address can come from the environment
rather than the scenario file.

### Participant attributes

`%% @participant.<name>` takes `key=value` pairs. An unknown key is warned
about and ignored.

| Attribute | Values | Meaning |
|-----------|--------|---------|
| `type` | `passthrough` (or `dut`) | A device under test: not run, its messages expected at the controlled peer |
| `bind`, `advertise_sip`, `advertise_media` | see above | Socket and advertised addresses |
| `target` | `host:port` | Where requests to this participant go; with `--as`, where other hosts reach it |
| `transport` | `udp`, `tcp`, `tls`, `ws`, `wss` | SIP transport |
| `tls_insecure` | `true` | Skip verifying the peer's certificate |
| `tls_server_name` | `sbc.example.com` | SNI and the name the peer's certificate is verified against |
| `origin` | `https://portal.test` | WebSocket `Origin` header ([SIP over WebSocket](#sip-over-websocket)) |
| `domain`, `auth_user`, `auth_pass` | | SIP domain and digest credentials ([Domain and digest credentials](#domain-and-digest-credentials)) |
| `codec` | `pcmu`, `pcma`, `opus`, `g722` | Offered codec ([Codecs, Opus and DTMF](#codecs-opus-and-dtmf)) |
| `media` | `webrtc` | ICE, DTLS-SRTP and rtcp-mux ([WebRTC media](#webrtc-media)) |
| `video` | `recvonly` | Add a receive-only video section to a WebRTC offer |
| `ice` | `true` | ICE on plain RTP ([ICE on plain RTP](#ice-on-plain-rtp)) |
| `srtp` | `sdes` | SDES-keyed SRTP; `media=webrtc` keys through DTLS instead |
| `srtp_crypto` | `AES_CM_128_HMAC_SHA1_80`, `AES_256_CM_HMAC_SHA1_80`, ... | SDES suite offered (default `AES_CM_128_HMAC_SHA1_80`) |
| `rtcp` | `off` | Send no RTCP |
| `rtcp_mux` | `true` | Multiplex RTCP on the RTP port ([RTCP multiplexing](#rtcp-multiplexing)) |
| `cn`, `send_cn` | `true` | Offer comfort noise; send it in silence ([Comfort noise](#comfort-noise)) |
| `clock_skew` | `-1000ppm` | Send WAV frames on a clock that far from true (negative is slow) |
| `reliable100rel` (or `reliable_100rel`) | `true` | Advertise 100rel; a 1xx marked `@reliable` is then sent reliably ([Reliable provisionals](#reliable-provisionals--update-prack--100rel--rfc-3311)) |
| `stir_cert`, `stir_key`, `stir_cert_url`, `stir_attest`, `stir_trust_anchors` | | STIR/SHAKEN signing and verification ([STIR/SHAKEN](#stirshaken)) |

### Per-step annotations

| Keyword | Example | Description |
|---------|---------|-------------|
| `@dialog` | `original` | Switch dialog context |
| `@timeout` | `5s` | Max wait for this step |
| `@header` | `From: <sip:alice@example.com>` | SIP header to set; a repeated name adds a row after the earlier ones (`From-User`, `From-Host`, `From-Display`, `To-User` keep the last). One the endpoint already sets (`Max-Forwards: 0`) replaces it; a list header (RFC 3261 §7.3.1), one dialog state is kept from (`Call-ID`, `CSeq`, `From`, `To`, `RSeq`, `RAck`) or a value sipgo cannot parse adds a row after it |
| `@action` | `pee.refer {"enabled": false}` | Run a registered action before the step |
| `@wait` | `10m` | Wait before the step, after its actions; a Go duration above 0 |
| `@options.answer` | `WXC1=none` | From this step on, set before its actions: how participants treat OPTIONS no step claims |
| `@assert.header` | `Contact contains example.com`, `Record-Route[*].host equals {msg.Contact.host}` | Assert on a header, or a part of its values (`NAME[SEL].PART`) |
| `@assert.ruri[.PART]` | `contains anonymous.invalid`, `.user format ^\+1` | Assert on the request's Request-URI or a part of it (request steps only) |
| `@assert.reason` | `equals Network Blocked` | Assert on the response's reason phrase (response steps only) |
| `@sdp.ptime` | `30` | Advertise this a=ptime (ms) in the step's SDP and drop a=maxptime. Signaling only: the endpoint keeps sending 20 ms packets |
| `@sdp.preview` | (none) | On an unreliable 18x: carry the answer as an early-media preview and start RTP |
| `@sdp.mode` | `delayed` | `early` (default), `delayed` (withhold the offer so it rides a later message) or `none` (withhold it with nothing later to carry it) |
| `@assert.sdp.*` | `crypto AES_CM_128_HMAC_SHA1_80`, `video declined` | Assert on SDP attribute |
| `@assert.tls.*` | `version range >=1.2` | Assert on TLS state |
| `@assert.body` | `contains SIP/2.0 200 OK`, `absent a=fingerprint` | Assert on message body (`absent` means the text is not in it) |
| `@body.part` | `application/sdp generated` | Add a multipart body part |
| `@assert.body.parts` | `count 2` | Assert total part count |
| `@assert.body.part` | `application/pidf+xml contains civicAddress` | Assert on a part, selected by content type |
| `@media` | `sendrecv 3s` | RTP direction and duration |
| `@media.play` | `audio/reference.wav`, `UAC=audio/tone-440.wav` | WAV (or Ogg Opus) file to play, optionally per participant |
| `@media.dtmf` | `UAC=1234*#` | RFC 4733 digits to send after playback |
| `@media.verify` | `both` | Verify audio: `uac`, `uas`, `both`, or `none`; any other value fails validation. Each recorded side needs a reference and a G.711 leg |
| `@media.expect` | `UAC=audio/reference.wav` | The audio a verified side should hear, for a peer sipmaid does not drive; wins over the peer's `@media.play` |
| `@media.playCount` | `3` | Play the file N times, `@media.playGap` apart |
| `@media.playGap` | `0s` | Pause between repeated plays, a Go duration of 0 or more (default `1s`); `0s` plays them back to back |
| `@media.playBurst` | `3` | Send the first N frames of each talkspurt back to back once the last is due; needs `@media.play`, `@media.playCount` 2 or more and a `@media.playGap` above `0s`; G.711 WAV only |
| `@media.playLate` | `25` | Send every Nth frame of a play one frame late, back to back before the next; N is 2 or more, 0 sends none late; needs `@media.play`; G.711 WAV only |
| `@media.hold` | `UAS` | Keep the named participants' streams going after this step's play until their next send, which continues them with no marker; G.711 and G.722 WAV only |
| `@media.verifyMin` | `0.97` | Minimum `@media.verify` score for the step, above 0 and at most 1 (default `0.7`) |
| `@media.echoMode` | `true` | The step's To writes back every RTP packet it reads, and From must get at least as many as it sent, less 5. Exclusive with `@media.verify` |
| `@assert.media` | `UAC bidirectional ssrc_stable` | Media stream checks |
| `@reliable` | | Send this 1xx reliably (RSeq, `Require: 100rel`); needs `reliable100rel=true` on the sender and 100rel in the peer's INVITE |
| `@retransmit` | `delay=500ms` | Above a step: the step is a byte-for-byte copy of its original's message, written outside the transaction the delay after the original or the copy before; at a controlled receiver, it takes a repeat. One line per copy. UDP only |
| `@assert.copies` | `1`, `count 1`, `range >=11` | How many times this request or response reached the receiver's transport, copies and retransmissions included (`range` is `>=N` or `LO-HI`, at least 1). Counted when the scenario ends, so it must outlast the retransmissions it counts ([Retransmission](#retransmission)) |
| `@allow_illegal` | | Skip a legality gate so a negative test can put the message on the wire: UPDATE before the first 1xx, a `@reliable` 1xx to an INVITE without 100rel, or a 2xx answering an offer with none of the participant's codecs |

### Media checks

| Check | Pass condition | Scope |
|-------|---------------|-------|
| `ssrc_stable` | Single inbound SSRC observed | single-leg |
| `ssrc_nonzero` | At least one SSRC observed, and none zero | single-leg |
| `ssrc_constant` | Every RTP packet the call received, from its start to the end of the step, carried one non-zero SSRC | single-leg |
| `bidirectional` | Sound in both directions: G.711 or G.722 energy, or for a codec sipmaid cannot decode (Opus) packets larger than a silence frame | single-leg |
| `no_clipping` | G.711 or G.722 audio received, with no sample saturated in the step's first 200 ms | single-leg |
| `level_steady=<dB>` | The audio packets received in the step's first 200 ms differ in level by at most the bound (e.g. `0.2dB`): a steady tone that a restarted coder or resampler alters, or a muted packet in it, fails | single-leg |
| `frames_in_order` | Each audio frame received from the labelled frames file (`audio/frames-1s.wav`) is the frame after the one before, from the previous `frames_in_order` take to the step's media end, across steps and SSRCs | single-leg |
| `rtp_continuous` | Each received SSRC keeps its sequence and timestamps continuous with arrival (`rtp_continuous=<duration>` sets the bound, 200ms by default) | single-leg |
| `rtp_max_gap=<duration>` | No wall-clock interval between consecutive received RTP packets in the step, or from the last one to the media's end, over the bound | single-leg |
| `rtp_absent` | No RTP packet received in the step, as through a hold the peer must not fill with comfort noise or silence | single-leg |
| `rtcp_present` | RTCP packets received (any type) | single-leg |
| `rtcp_generated` | RTCP packets sent (any type) | single-leg |
| `rtcp_absent` | No RTCP packets received | single-leg |
| `rtcp_sr_present` | At least one inbound Sender Report | single-leg |
| `rtcp_rr_present` | At least one inbound Receiver Report | single-leg |
| `rtcp_round_trip` | A received report about this participant's SSRC echoes an SR it sent (LSR, RFC 3550 §6.4.1): RTCP flowed both ways. The collectors keep running after the step until it lands, 15s from the step's start at most | single-leg |
| `rtcp_report_ssrc_known` | An SR or RR received, and each of its report blocks names an SSRC this participant sent in the step: none for SSRC 0 or a source the peer did not hear. A report with no block passes, as from a peer that has received no RTP yet. The collectors keep running after the step until a report lands, 15s from the step's start at most | single-leg |
| `rtcp_loss_none` | A report block received, and every one has fraction lost and cumulative lost 0. Cumulative lost counts from the stream's start, so loss in an earlier step fails it. The collectors keep running after the step until a block lands, 15s from the step's start at most | single-leg |
| `rtcp_pli_present` | At least one inbound Picture Loss Indication (RFC 4585 PSFB) | single-leg |
| `rtcp_fir_present` | At least one inbound Full Intra Request (RFC 5104 PSFB) | single-leg |
| `rtcp_nack_present` | At least one inbound Generic NACK (RFC 4585 RTPFB) | single-leg |
| `cn_present` | Comfort noise received (PT 13, or the negotiated CN type) | single-leg |
| `cn_generated` | Comfort noise sent in the step | single-leg |
| `cn_in_speech_absent` | Audio received on a negotiated audio type, and no CN packet in an audio frame's slot: audio one sequence number before and after it on its SSRC, each one frame step away in timestamp, marked or not, as a sender fills a frame that missed its read | single-leg |
| `cn_only` | Comfort noise received and no audio packet (the negotiated audio codec), as from an SBC that sends CN in place of silent audio | single-leg |
| `rtcp_mux_negotiated` | Local and remote negotiated SDP both carry `a=rtcp-mux` | single-leg |
| `rtcp_mux` | `rtcp_mux_negotiated`, and the peer's RTCP arrived on the RTP port; needs `rtcp_mux=true` | single-leg |
| `srtp_secure` | Every RTP and RTCP datagram received in the step authenticated under the negotiated SDES key, checked independently of diago, and at least one RTP; needs `srtp=sdes` | single-leg |
| `srtcp_present` | SRTCP authenticated under the negotiated key arrived in the step, as through an `a=inactive` hold; needs `srtp=sdes` | single-leg |
| `rtcp_passthrough` | SBC forwards SR/RR with same source SSRCs end-to-end | cross-leg (use `@assert.media both`) |
| `rtcp_terminated` | SBC observed on both legs but with zero SSRC overlap (transcoding) | cross-leg (use `@assert.media both`) |

Checks on received RTP (`ssrc_stable`, `ssrc_nonzero`, `bidirectional`,
`no_clipping`, `cn_present`, `cn_in_speech_absent`, `dtmf_telephone_event`) make the participant
read its RTP for the step, without `@media.verify`. `both` names the media
step's Note participants, else the controlled participants of the active
`@dialog`; a check that resolves to no one fails.

`rtp_codec=<name>` is a property, not a check: it passes when every audio
packet the participant sent and received during the step carried that
codec's payload type, at least one each way. Comfort noise and
telephone-event packets are ignored. The name maps to its payload type
through the codecs the committed media session negotiated, so a rejected or
unanswered re-INVITE does not move it; on an endpoint that cannot report
those, through the last SDP each way (static PCMU, PCMA and G722 without an
rtpmap).
Unlike `codec=`, which reads the SDP, it reads the RTP itself, so it proves
which codec a re-INVITE moved each side to.

```
%% @media sendrecv 3s
%% @media.play UAC=audio/tone-440.wav
%% @media.play UAS=audio/tone-880.wav
%% @assert.media both rtp_codec=PCMA
Note over UAC,UAS: RTP Media
```

`onset=<duration>` is the plan's "no clipping at answer": the first packet
carrying sound that X received arrived within the bound of the first one
its peer (the step's other leg, also controlled) sent. A start the DUT
clipped shows as a late onset. `no_clipping` is sample saturation, a
different thing.

`rtp_continuous` covers the RTP X received since its previous
`rtp_continuous` assertion, the call's start for the first, so a splice
during signaling between two media steps is judged. Per SSRC, a confirmed
sequence restart fails (RFC 3550 A.1), and so does a relative transit
(arrival gap minus timestamp gap, RFC 3550 §6.4.1) over the bound: a
timestamp jump either way, or a clock that stood still across a pause
(§5.1). A new SSRC is a new source and is not judged across. A
telephone-event is timed once, as sent at its start: the timestamp of its
first packet, the one with the marker (RFC 4733 §2.5.1.4), against that
packet's arrival, so an event the sender stamps off the audio's clock (a
stream that starts with a digit at another timestamp than the audio after
it) fails. Its updates and end packets, which repeat the start timestamp,
are not timed, nor is an event whose marked start was lost. On an SDES call only authenticated packets count. The call
then runs on sipmaid's own sockets, which stamp each packet on arrival. Not
on a `media=webrtc` participant or in a benchmark. sipmaid's sender
advances its timestamp through its own pauses between media steps.

`rtp_max_gap=<duration>` reads the same transport over the step: the
longest interval between consecutive RTP packets X received, and from the
last one to the end of the step's media (before the collectors' tail), is at
most the bound. Every packet counts: comfort noise, telephone-events,
duplicates, any SSRC. The time from the step's start to its first packet
does not count, so RTP starting a little after the ACK cannot fail a tight
bound; no packet at all fails. It catches what `rtp_continuous` cannot: a
sender that pauses and resumes with continuous sequence numbers and a
timestamp advanced by the pause keeps the relative transit near zero. A hold
sends no RTP by design, so assert it on a step that expects media. Rejected
where `rtp_continuous` is.

`level_steady=<dB>` measures each audio packet the participant receives in
the step's first 200 ms, the window `no_clipping` reads, from when the
participant's media is ready (an ICE leg connected): its RMS level in dBFS
on G.711, or on G.722 as decoded, a silent packet at -96 dBFS. It passes
when the highest and lowest differ by at most the bound, and fails with
fewer than two packets or with none above silence (about -51 dBFS). A
failure names the first packet and the one farthest from it by sequence
number and SSRC. It is meant for a steady tone that is already playing when
the step starts, kept going from the step before with `@media.hold`: silence
at the window's start fails it. A tone with a whole number of cycles per 20
ms (a multiple of 50 Hz, such as `audio/tone-1khz.wav`) keeps one level to
within 0.02 dB; 440 Hz varies by about 0.15 dB from packet to packet, so
`0.2dB` needs such a tone. On G.722 the first packet of a new stream (a
fresh encoder and decoder) reads up to about 0.2 dB low even at 1 kHz, more
for a louder tone, so assert it after a stream's first packet. G.722 is
decoded per SSRC: a relay that changes the SSRC while the sender's encoder
runs on fails the check by far, as a receiver that resets its decoder on a
new SSRC would hear. With `no_clipping` the tone must also peak below its
threshold; the repo's tones do not. Only packets that arrive after the
step's collectors start are judged: a frame that arrives between steps, with
the 200 OK, is not. A plain sender that arms its RTP late can still leave
the window empty. It reads level only: a click that keeps the packet's
energy passes. Rejected on a DUT named directly and on an Opus participant
(`tests/media-level-steady.md`, `tests/media-level-steady-g722.md`).

`frames_in_order` checks which audio frames arrive, where `rtp_continuous`
checks their RTP: a relay that drops or repeats a frame and renumbers its
packets keeps the RTP continuous. The sender plays `audio/frames-1s.wav`
(8 kHz mono, 50 frames of 20 ms, frame k a sine at 300 + 50k Hz holding
6 + k whole cycles, peak 4300; `go test ./pkg/media -run TestFramesWAV
-frames.update` writes it from `media.FramesPCM`). Each received 20 ms
G.711 or G.722 packet is labelled by the frequency, among the 50, that
holds the most of its power (Goertzel), when it holds at least 30% of the
packet's energy. Up to the first packet labelled 0 every packet is skipped,
so ringback or another tone before the file is not judged; after it, each
packet must be the next labelled frame: the label after the one before (49
is followed by 0) and, on the same SSRC, the next sequence number, its timestamp one frame (160) on. A frame
missing, repeated or without a label, comfort noise and audio of another
ptime fail, and the last labelled frame must arrive within 100 ms of the
step's media end. A packet counts in the step its arrival falls in: one
that arrives after the step's media end counts in the next step. A G.722
packet on another SSRC than the packet before may have no label (a G.722
decoder for a new SSRC starts from silence) and counts as the next frame;
a packet without a label on another SSRC in another codec, such as comfort
noise, fails. Labels repeat
every 50 frames, so a loss of exactly 50 frames is not seen. On the sending
leg, play the whole file and keep it going with `@media.hold` until the
last take: a new play, a play cut short, a `playGap` (CN with `cn=true`)
or DTMF restarts or pauses the frames and fails. The last frame carries over from step to
step, so with `@media.hold` a frame lost at an answer between two steps
fails the later one (`tests/media-frames-in-order.md`). It does not judge
the audio inside a frame (`level_steady` does). A path whose delay puts
packet boundaries 9 to 11 ms into the file's frames labels some packets
with the next frame and fails. Rejected on a DUT named directly, on an Opus
participant and in a benchmark.

Both time the path, not sipmaid: playback, DTMF and comfort noise each send
on a schedule, so a stall of the sipmaid process delays their packets
rather than dropping them, and the receiving side of the same run takes
that lateness off each packet's arrival, matching the frame by SSRC, sequence,
timestamp and payload type, or by the last three when a relay rewrote the
SSRC. A frame no scheduled write sent, from a real peer or a relay that
renumbers, is timed on arrival as before.

`rtp_absent` passes when no RTP datagram reached the participant's RTP port
from the step's start through the collectors' tail. Every datagram counts:
comfort noise, generated noise, and SRTP that fails authentication. Rejected
where `rtp_continuous` is.

`ssrc_constant` reads the same transport, over the whole call rather than a
window: every SSRC received since the call began, signaling between media
steps included, as of the end of the asserting step. One non-zero SSRC
passes; the failure lists each SSRC with its packet count. `ssrc_stable`
judges one step only. Telephone-events share the audio SSRC and count; CN
on its own SSRC is a second source. It reads the participant's one media
stream, so `validate` rejects it on a participant with INVITEs on more than
one dialog, as well as where `rtp_continuous` is rejected.

```
%% @assert.media UAC rtp_continuous
Note over UAC,UAS: Before the transfer
%% ... transfer signaling ...
%% @assert.media UAC rtp_continuous=100ms
Note over UAC,UAS: After it
```

`@sdp.preview` on an unreliable 18x puts the answer on it as an early-media
preview (RFC 6337 §3.1.1): both sides start RTP, the UAS when it sends it
and the UAC when it applies it, before the 2xx, which still answers. An
18x previewing an offer (to a bodyless INVITE) starts nothing; the ACK
answers the 2xx's.

```
%% @sdp.preview
UAS-->>UAC: 183 Session Progress
%% @media sendrecv 2s
%% @media.play UAC=audio/reference.wav
%% @media.play UAS=audio/reference.wav
%% @assert.media both bidirectional onset=100ms
Note over UAC,UAS: Early media
```

### DUT (device under test)

```
%% @participant.DUT type=passthrough target=10.0.0.1:5060
```

The DUT sits between controlled endpoints. Sipmaid sends to it and expects forwarding. Setup/teardown hooks provision the DUT via Go code.

## Architecture

```
cmd/sipmaid/       CLI (validate, run, version)
pkg/parser/        Mermaid → test definition AST
pkg/types/         Core types (Step, AssertRule, BenchmarkConfig)
pkg/validate/      Pre-run validation
pkg/runner/        Functional + benchmark execution engines
pkg/endpoint/      SIP endpoint abstraction (sipgo/diago)
pkg/media/         RTP/RTCP media collectors
pkg/assert/        Assertion evaluation (header, SDP, TLS, body)
pkg/dialog/        Multi-dialog state machine
pkg/generate/      Number generation (patterns, file pools)
pkg/report/        Markdown and JSON reports
pkg/capture/       Per-endpoint pcap writer
pkg/sipmime/       Multipart body assembly and parsing
pkg/stirshaken/    STIR/SHAKEN PASSporT signing and verification
pkg/audio/         PCM audio comparison, Ogg Opus demuxing
pkg/webrtc/        ICE transport, RTP/RTCP demux and WebRTC SDP for media=webrtc
pkg/rtpmux/        RTP and RTCP PacketConns over one flow (WebRTC, rtcp_mux=true)
pkg/sdp/           SDP media sections: audio for diago, the rest declined in the answer
pkg/variables/     {variable} resolution
pkg/setup/         Setup/teardown interface
```

## License

MIT. See [LICENSE](LICENSE).
