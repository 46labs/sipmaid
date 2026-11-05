# Cluster 5: Media Diagnostics + Cert Assertion Library

**Date:** 2026-06-03 (updated 2026-06-04 for sub-cycle #1+#2 squash-merge to main; new branch for #3-#9)
**Status:** Closed. #1 and #2 in `4d3d6c4`; #3, #4, #5 and #7 (SDP-echo smoke) in `b1558b4` (v0.1.21). #6, #8, #9 and wire-side #7 deferred (see Revised closeout).
**Branch:** `feat/cluster-5-remainder` (sub-cycles #3-#9). Prior branch `feat/cluster-5-media-diagnostics` is consumed.

## Decision Record

<<<<<<< v1
v1 scope = full cert assertion library coverage (cert plan §5 items
7-14) plus the original roadmap §5 (B3 + B4 + D4). Earlier framing
that split this into "tight (B3+B4+D4)" vs "expanded" was rejected:
splitting one cohesive body into a "5 + 5b" just doubles release
cycles for PEE without de-risking the work. Shipped as one cluster-2
shape body of work on a single branch, iterative sub-cycle landings
with codex review between each.
=======
>>>>>>> v1

## Scope

Cluster 5 adds the media-plane primitives and assertion surface
needed to write the MS Teams DR SBC cert §11.3.5-6, §11.4.1, and
§11.4.3-4 tests against sipmaid as the proxy persona. Cert plan §5
items 7-14 (the reusable assertion library) are the acceptance
target.

### In scope (9 sub-cycles)

| # | Sub-cycle | Cert §5 item | Depends on | Status |
|---|-----------|--------------|------------|--------|
| 1 | RTCP type parsing (SR / RR / SDES / BYE / PSFB / RTPFB) — replace counter-only with `pion/rtcp` type-aware parsing | #10 foundation | — | **SHIPPED** main `4d3d6c4` (was `9f28926`) |
| 2 | `@assert.media.*` operator surface — expose current 8 checks + new RTCP-type checks + SDES SDP-shape as scenario-level annotations | #7, #9, #10 | 1 | **SHIPPED** main `4d3d6c4` (was `2a2e23a` + `1c7197d`) |
| 3 | pcap export (`gopacket`, libpcap format) — SIP + RTP + RTCP capture per-test under `results/<test>/capture.pcap` | roadmap D4, cross-cutting debug | — | **SHIPPED** `a66ebe8` on `feat/cluster-5-remainder` |
| 4 | DTMF telephone-event (RFC 2833) — receive-side detect + event-code parse; track per-event log on Collector | #13 | — | **SHIPPED** `8d8e691` on `feat/cluster-5-remainder` |
| 5 | Comfort noise generation — extend the detect-only CN path to also send CN packets during silence windows | #14 | — | **SHIPPED** `a67d347` on `feat/cluster-5-remainder` |
| 6 | SRTCP type-aware parsing — distinguish from SRTP, count separately, expose as `srtcp_recv` / `srtcp_sent` on Stats | #8 partial, #12 partial | 1 | deferred — future cluster-5 cycle |
| 7 | rtcp-mux transport validation — SDP-echo smoke check only (wire-side validation deferred — diago v0.28.0 lacks mux support; see Known Limitations) | #11 partial | 1 | **SHIPPED** (scoped) main `b1558b4` |
| 8 | SRTP-encryption verification — assert wire packets actually encrypted with SDES keys; negative: detect plain RTP when SRTP was negotiated | #8 | — | deferred — future cluster-5 cycle |
| 9 | Codec edges — PCMA (A-law) decode parity with µ-law; codec-list configuration on scenario SDP; codec-priority assertion | roadmap B4 | — | deferred — future cluster-5 cycle |

### Dependency graph

```
1 ──┬─→ 2
    ├─→ 6
    └─→ 7

3, 4, 5, 8, 9 — independent
```

Implementation order: **1 → 2 → 3 → 4 → 5 → 6 → 7 → 8 → 9**. Order
1, 2 first (foundation + operator surface unblocks scenario authors
on PEE immediately). Order 3 third (pcap is the highest-leverage
debug accelerator). Remainder by dependency-readiness; can re-order
within the independent set.

**Revised closeout (2026-06-08)**: `feat/cluster-5-remainder` ships
sub-cycles #3, #4, #5, and **#7 (scoped — SDP-echo smoke only)**.
Sub-cycles #6, #8, and #9 plus the **wire-side #7** are deferred to a
future cluster-5 cycle. Rationale in sub-cycle #7 entry below: diago
v0.28.0's lack of rtcp-mux support escalates wire-side #7 into a
spec-worthy libpcap-live integration that does not fit "small chunk
for this branch." Squash-merging now ships ~5 of 9 sub-cycles' value
plus closes several #3/#5 carry-overs, and unblocks PEE scenario
authors for DTMF, CN, mux-negotiation smoke, and pcap debug.

### Known limitations (documented during cluster-5 codex review, not in scope to close)

1. **`rtcp_passthrough` only verifies SR/RR forwarding, not feedback
   RTCP (PLI/FIR/NACK) or SDES/BYE.** Diago v0.28.0's `writeRTCP`
   (`emiago/diago@v0.28.0/media/rtp_session.go:527-569`) only
   constructs `SenderReport` or `ReceiverReport`, so sipmaid's send
   hook never fires for other RTCP types. The collector's
   `RTCPSent` counters for SDES/BYE/PLI/FIR/NACK/Other are
   structurally always zero, making per-type passthrough matching
   on those types a guaranteed false-fail in any cert §11.3.6
   transcoding-off run where the SBC forwards feedback. We
   therefore limit `matchRTCPPassthrough` to SR + RR + SSRC
   continuity. Verifying feedback-RTCP passthrough on the wire
   requires either an alternative endpoint with a hook beneath
   diago or external packet injection — both deferred.

2. **Asymmetric cert §11.3.6 topologies cannot be expressed as a
   single check.** The cross-leg primitives assert symmetric
   behavior (passthrough in both directions, or terminated in both
   directions). A scenario where the SBC passes through one
   direction and terminates the other isn't a single cell of the
   cert matrix but can occur as a defect. A future `direction:`
   modifier on cross-leg checks (e.g.,
   `@assert.media both rtcp_passthrough A→B`) would address this;
   deferred.

### Out of scope (explicit non-goals)

- ICE / STUN / TURN / DTLS-SRTP — separate Media Bypass cluster
- Multi-FQDN proxy listening (cert §11.11.1) — separate proxy-persona cluster
- PSTN trunk persona (transport matrix, IVR responder, non-E.164) — separate cluster
- PKI fixture / cert variants (wildcard SAN, IP-in-Contact negative) — separate cluster
- ≥90-min long-running cert tests (`114110`, `114111`, `1144x/30min`) — these USE cluster-5 primitives but live in PEE
- Opus / G.722 / G.729 codec support — G.711 (µ-law + A-law) is what the cert plan baseline carrier codec requires
- DTMF generation (send-side) — defer unless a cert test requires sipmaid to drive DTMF

## Per-Sub-Cycle Acceptance Criteria

### #1 RTCP type parsing

- Replace `Collector.OnRTCPRead`/`OnRTCPWrite` counters with packet-type parsing via `pion/rtcp.Unmarshal`.
- Extend `Stats` with per-type counters: `SR`, `RR`, `SDES`, `BYE`, `PSFB.FIR`, `PSFB.PLI`, `RTPFB.NACK`.
- Implement the currently-stubbed `rtcp_passthrough` cross-leg check (compares inbound-RTCP on leg A vs outbound-RTCP on leg B for the same SSRC, within a tolerance).
- Tests: pion/rtcp packet fixtures injected via OnRTCPRead, verify each type counter increments.
- Files: `pkg/media/{stats,collector,evaluate}.go`, new `pkg/media/collector_test.go` cases.
- Codex review prompt: "Does the cross-leg passthrough comparison handle the case where one side is the SBC's regenerated RTCP (transcoding on) and the other side is the original carrier RTCP? Confirm the rtcp_behavior(transcoding, trunk_rtcp) matrix per cert §5 item 10 is fully expressible by the parsed types."

### #2 `@assert.media.*` operator surface

- Promote the existing `EvaluateCheck` named checks + the new RTCP-type checks from #1 to `@assert.media.<check>` scenario annotations.
- Wire through `pkg/parser` annotation parsing + `pkg/assert` evaluation + `pkg/report` rendering.
- Wire cross-leg evaluation: when a scenario carries an `IsCrossLegCheck` check and exactly two media collectors are active, route to `EvaluateCrossLegCheck(statsA, statsB)` instead of the single-leg path. Document the >2-collector behavior (currently undefined; defer N-leg pairing).
- SDES SDP-shape coverage is already supplied by the existing `@assert.sdp crypto:` operator (`pkg/assert/sdp.go` `sdpCrypto`); no new operator needed for cert §13.2-13.4.
- Add `rtcp_absent` single-leg check — passes when `RTCPRecv.Total() == 0`. Required to express cert §11.3.6.4/.6 cells (trunk omits RTCP) without dragging in a generic negation operator.
- Add `rtcp_terminated` cross-leg check — passes when the SBC has terminated and regenerated RTCP (mirror of passthrough: SSRCs DON'T continue but RTCP IS present on both sides). Required to express cert §11.3.6.3/.5 cells (transcoding on, SBC regenerates).
- Tests: scenario `.sipmaid` file with `@assert.media.ssrc_stable` etc.; parser test; runner integration test.
- Files: `pkg/parser/parser.go`, `pkg/assert/assert.go`, `pkg/report/functional.go`, `pkg/runner/runner.go` (cross-leg routing), `tests/cluster5_media_assertions.sipmaid` (new).
- Codex review prompt: "Are the operator names aligned with the existing `@assert.<domain>.<subject>` grammar? Any conflict with cluster-3 `@assert.events.contains` namespace? Does the cross-leg routing handle the case where a scenario has >2 active collectors (today's `lastMediaCollectors` map can grow beyond 2 for forking)?"

### #3 pcap export

- New `pkg/capture` package wrapping `github.com/google/gopacket/pcapgo`.
- Diago endpoint: on `Start`, open a per-endpoint pcap writer; tap inbound/outbound RTP+RTCP via the existing observer hooks; tap SIP via a new MessageLog hook.
- Runner: on test completion, flush + close the pcap; persist under `results/<test-name>/capture.pcap`.
- Scenario-opt-out via `@capture none` annotation (default on).
- Tests: integration test asserts pcap file written + parseable (open + read first packet via `gopacket`).
- Files: `pkg/capture/*.go` (new), `pkg/endpoint/diago.go` hook wiring, `pkg/runner/runner.go` flush call, `pkg/parser/parser.go` for `@capture` annotation.
- Codex review prompt: "Pcap file format choice — pcapng vs pcap? Pcap is simpler and tshark/Wireshark read both; pcapng supports per-flow metadata but is more complex. Confirm pcap is the right call for cert debugging."

### #4 DTMF telephone-event (RFC 2833)

- Extend `Collector.OnRTPRead` to detect telephone-event PT (96-127 range, configurable via SDP `a=rtpmap:96 telephone-event/8000`).
- Parse event payload: event code (0-15 typically, 0-16 with flash hook), end-of-event bit, duration.
- Extend `Stats` with `DTMFEvents []DTMFEvent` log; new check `dtmf_telephone_event` validates PT range + events seen.
- Tests: fixture RTP packets with DTMF payloads; collector test asserts events parsed.
- Files: `pkg/media/{stats,collector,evaluate}.go`.
- Codex review prompt: "RFC 2833 says payload type is dynamic (96-127). Does the collector handle the case where the negotiated PT is read from SDP `a=rtpmap` rather than hardcoded, and where re-INVITE renegotiates the PT mid-call?"

<<<<<<< sdp-pt-plumbing
**Decision (2026-06-04, codex round 5)**: heuristic dynamic-PT detection
chosen over SDP `a=rtpmap` plumbing. Detection accepts any PT in 96-127
with a payload that is a positive multiple of 4 bytes and a valid
telephone-event shape in every block. Re-INVITE PT renegotiation
naturally works because detection isn't pinned to a specific PT.

Trade-off: a non-DTMF dynamic-PT stream whose payload happens to
satisfy the shape filters (4-byte chunks + reserved-bit clear + event
0-16) would false-positive. Realistic candidates: RFC 3389 CN
remapped to a dynamic PT (rare), or synthetic test traffic
inadvertently using PT 101 with small payloads. RED (RFC 2198) is
naturally excluded (F-bit forces byte-0 ≥ 0x80, exceeds event max).
Standard Opus DTX is 1-2 bytes, not 4.

Hybrid escalation (SDP-plumbed PT with heuristic fallback) is the
right move if a real cert scenario surfaces a false positive. For
cluster-5 cert scope — which uses PT 101 with real telephone-event
payloads — the heuristic is sufficient.
=======
>>>>>>> sdp-pt-plumbing

### #5 Comfort noise generation

- Extend the RTP send path to emit CN (PT 13) packets at a configurable interval during silence windows.
- Silence detection: when no audio frame is queued for >N ms, transition to CN-send mode.
- Configurable per-scenario via `@media.send_cn true/false` annotation.
- Tests: scenario sends nothing for 1s, asserts `cn_recv > 0` on peer.
- Files: `pkg/endpoint/diago.go` or `pkg/media/` send path (verify current send path), `pkg/parser/parser.go`.
- Codex review prompt: "Does CN generation race the audio-frame queue when audio resumes? Confirm the transition from CN-send back to audio-send is clean and doesn't drop the first audio frame."

<<<<<<< sub-cycle-5-decisions
**Decisions (2026-06-04 implementation, codex round 7 to confirm)**:

1. **Write-serialization mutex**: `d.sendMu` is acquired by both PlayAudio
   (across the entire play loop) and the CN goroutine (per emit). The
   diago v0.28.0 `RTPPacketWriter.WriteSamples` uses RLock around shared
   mutable state, which is not safe for concurrent writers — sendMu is
   the cluster-5 #5 fix. PlayAudio's first audio frame waits at most
   one in-flight CN write (~microseconds), never drops.

2. **CN send path bypasses RTPSession.WriteRTP**: diago v0.28.0 has a
   bug in `(*RTPSession).WriteRTP` — when the PT is not in the
   negotiated codec list (which is always the case for PT 13 because
   CN isn't in the default codec set), it returns the "unknown media
   codec" error WITHOUT releasing `s.rtcpMU`. The next WriteRTP call
   deadlocks forever. See diago v0.28.0
   `media/rtp_session.go:337-341`. Sub-cycle #5 emits CN via
   `(*MediaSession).WriteRTP` directly, bypassing the broken stats
   path. Trade-off: CN gets its own SSRC + sequence + timestamp
   counters, forming a separate "stream" from PlayAudio's audio
   stream. RFC 3389 allows this; cluster-5 cert receivers count
   CN-PT presence, not seq/ts continuity with audio.

3. **Send-side verification, not receive-side**: diago v0.28.0 drops
   inbound PT 13 packets at the receive path because CN isn't in the
   negotiated codec list (`rtp_session.go:238-241`). The
   cluster-5 #5 evidence is therefore the SENDER's `Stats.CNSent`
   field (set by `Collector.OnRTPWrite` when PT=13), exposed via the
   new single-leg check `cn_generated`. The existing `cn_present`
   check (receive-side `CNDetected`) requires CN in the codec list
   — out of scope for sub-cycle #5; revisit alongside cluster-5 #9
   (codec edges) or a separate SDP-codec-extension follow-up.

4. **Observer fan-out fires regardless of WriteRTP error**: see
   `pkg/endpoint/rtp_observer.go` — diago's post-send stats error
   would otherwise suppress legitimate observer fires for any
   wire-sent packet whose PT is outside the negotiated codec list.
=======
>>>>>>> sub-cycle-5-decisions

### Known Limitations (sub-cycle #5)

1. **CN uses a separate SSRC + seq + ts stream** from PlayAudio's
   audio — see decision #2 above. Wireshark renders them as two
   distinct streams sharing the local IP:port. Acceptable for
   cluster-5 cert which counts CN-PT presence; future sub-cycle
   replaces with single-stream CN.
2. **CN at the receiver requires CN in the codec list**. diago
   v0.28.0 drops inbound CN packets at the read path. Receive-side
   verification (`cn_present`) for endpoints generating CN over
   sipmaid → sipmaid currently does NOT work; verify via the
   sender's `cn_generated`.
3. **diago v0.28.0 `RTPSession.WriteRTP` rtcpMU leak**: documented
   upstream bug (`rtp_session.go:337-341`) — when packet PT not in
   codec list, returns error WITHOUT releasing the mutex. Sub-cycle
   #5 works around by bypassing RTPSession for CN; a future diago
   upgrade should fix it and let us re-unify the send path.
4. **Observer fires on `OnRTPWrite` may be phantoms** (codex round 7
   M3): a real UDP write failure returns from MediaSession.WriteRTP
   BEFORE the wire send. The observer still fires. `Stats.CNSent`
   should be interpreted as "sender attempted" not "wire-delivered."
   Strict wire-delivery proof requires the pcap (sub-cycle #3
   capture). Documented on the `RTPObserver` interface.
5. **CN ts increment hardcoded to 8 kHz** (codex round 7 L3): see
   `cnSampleRateTS = 800` comment. Re-derive when cluster-5 #9 adds
   wideband codec support.

### Follow-up gaps deferred from sub-cycle #5

- **L1**: Stop-racing-initRTP could leave an orphaned (no-op) CN
  goroutine that closes its own cnDone with no waiter. Harmless;
  noted for future hardening.
- **L2**: CN SSRC + seq + ts use `math/rand` default source. Cert
  reproducibility would benefit from per-endpoint seeded source.
  Defer to a future test-reproducibility pass.
- **L4**: No sustained PlayAudio + CN coexistence integration test
  (current burst is ~200 ms). A 1 s audio / 500 ms silence / 1 s
  audio scenario would prove CN resumes between bursts and audio
  resumes cleanly after CN. Defer until a real cert scenario
  demands it.

### Codex Round 7 (sub-cycle #5)

Codex `exec` toolchain stalled on stdin for two consecutive dispatch
attempts (2026-06-04 and 2026-06-08). Review-cycle agent fell back to
single-reviewer (claude-only) review against the same checklist.
Findings: 1 BLOCKER (duplicate plan-table row) + 2 HIGH (marker-block
non-conformance reframed as established pattern; interleave test
fragility against diago read-path drop) + 4 MEDIUM (Stop cancel
snapshot not under d.mu; emitCN fan-out drift risk; observer-fires-
on-err docstring tightening; SendCN=false negative test) + 4 LOW (L1
orphan goroutine, L2 rand seed, L3 8 kHz comment, L4 sustained
coexistence test). BLOCKER + 2 HIGH + 4 MEDIUM closed; L3 annotated;
L1/L2/L4 documented as follow-ups above. Once the codex toolchain
issue is resolved, sub-cycle #5 should be re-reviewed against
committed state — the round-3 completeness pattern remains the
authoritative gate for promoting findings to "both confirm."

### #6 SRTCP type-aware parsing

- Distinguish SRTCP packets from SRTP packets at receive time (SRTCP has the E-flag at byte 8 + index; both arrive on the same socket unless rtcp-mux=false).
- Decrypt SRTCP using the negotiated SDES keys (already present in pion/srtp's Context).
- Parse the inner RTCP per #1; expose `srtcp_recv` / `srtcp_sent` separately on Stats.
- Tests: SRTP-enabled scenario asserts `srtcp_recv > 0` during hold (which is also exercised by #8 SRTP verification).
- Files: `pkg/media/collector.go`, possibly new helper in `pkg/endpoint/`.
- Codex review prompt: "Does the SRTCP parse path correctly handle the SRTCP_E flag and not double-count when rtcp-mux is in effect?"

### #7 rtcp-mux transport validation

**This branch (scoped delivery): SDP-echo smoke check only.** Wire-side
validation is deferred — see "Known Limitations" below.

Scoped scope shipped on `feat/cluster-5-remainder`:
- New `Stats.LocalSDPRTCPMux` + `Stats.RemoteSDPRTCPMux` populated by
  the runner from the endpoint's `LastSentBody` / `LastReceivedBody`
  via a small `media.HasSDPRTCPMux` helper (line-anchored attribute
  match per RFC 5761 §5.1.3).
- New `@assert.media rtcp_mux_negotiated` check: passes when (a) our
  SDP offered `a=rtcp-mux`, (b) the peer's SDP echoed it, and (c)
  any RTCP arrived (`RTCPRecv.Total() > 0`). Files: `pkg/media/
  sdp_mux.go` (new), `pkg/media/evaluate.go`, `pkg/runner/runner.go`
  (`getCollectorStats` enrichment), `pkg/validate/validate.go`.
- Used for mediabridge mux-negotiation smoke testing: confirms the
  DUT agrees to mux in SDP and emits RTCP at all. Does NOT confirm
  the DUT honors mux on the wire (destination port).

**Deferred to a future cluster-5 cycle** (full original spec):
- Wire-side validation: assert RTCP packets arrive on the RTP port
  (not the +1 port) when mux is negotiated.
- New check `@assert.media.rtcp_mux_honored`: passes if RTCP packets
  observed AND all arrived on the RTP port; fails if any RTCP arrived
  on the +1 port.
- Carry-over from #3: `pkg/endpoint/capture.go` records RTCP port as
  RTP+1. Fix by plumbing real RTCP port from the collector.

Why deferred (codex review prompt answer):
> "How does the collector know the 'RTP port' vs 'RTP+1 port'? Likely
> needs the endpoint's local RTP port passed in at Collector
> construction."

Answer: diago v0.28.0 does NOT support rtcp-mux on either side.
(a) On send, diago always writes RTCP via `rtcpConn` regardless of
SDP — sipmaid as a sender can't honor mux. (b) On receive,
`RTPSession.ReadRTP` drops RTCP arriving on the RTP socket (treats
it as RTP, fails the codec check, returns `(0, nil)`). The observer
chain never sees it. (c) diago's `RTPReadStats` does NOT expose the
source port of received RTCP packets through the `OnReadRTCP`
callback. The ~50 LOC estimate in the original plan was incorrect.

The proper fix requires either (i) a libpcap-live raw-socket sniffer
running in parallel with diago to capture wire frames independently
(~200-300 LOC + CAP_NET_RAW in CI), (ii) waiting for a diago version
that supports rtcp-mux, or (iii) a sipmaid-side socket-layer rework.
None fits the "small chunk for this branch" scope; logged as a
deferred sub-cycle.

### #8 SRTP-encryption verification

- New check `@assert.media.srtp_secure`: verifies each inbound RTP packet was actually SRTP-encrypted (i.e., the unprotected payload differs from the protected payload, OR successful decryption with the negotiated key).
- Negative path: if SDP negotiated SRTP but an inbound packet decrypts as plain RTP, fire `EventSrtpViolation` on the dialog event log.
- Tests: SRTP scenario passes; manual negative fixture (force-disable SRTP on one side post-SDP) fires the violation.
- Files: `pkg/endpoint/diago.go` RTP receive path, `pkg/dialog/state.go` new event, `pkg/media/evaluate.go`.
- **Carry-over from #3**: `pkg/endpoint/capture.go` currently skips RTP/RTCP capture entirely when `d.cfg.SRTP != ""` to avoid recording decrypted packets as plaintext (codex round 4 BLOCKER 2). This sub-cycle should reopen capture for SRTP scenarios by hooking the encrypted bytes BEFORE the SRTP decrypt context — either via a custom pion/srtp wrapper on the diago session or by capturing at the UDP read level. Whichever approach is chosen, `captureRTP` / `captureRTCP` must be updated to honor it.
- Codex review prompt: "Is there a clean way to verify 'this packet was decrypted with SRTP context' without re-implementing pion/srtp's bookkeeping? If the diago wrapper exposes a 'decrypted-vs-plain' marker per packet, the collector can just count."

### #9 Codec edges

- Add PCMA (A-law, PT 8) decoding parity with µ-law in `Collector` energy/clipping path.
- Add `@media.codec_list` annotation to scenarios for explicit codec offering (e.g., `@media.codec_list PCMU,PCMA,telephone-event`).
- Add `@assert.media.codec_negotiated <codec>` to verify the peer-selected codec.
- Add `@assert.media.codec_priority_respected` to verify the negotiated codec was first in the offer list (or otherwise per preference rules).
- Tests: scenario offers PCMU+PCMA, peer answers PCMA, assertion verifies; scenario offers reordered list, asserts priority honored.
- Files: `pkg/media/collector.go` (A-law decode), `pkg/parser/parser.go` (annotations), `pkg/endpoint/endpoint.go` (codec-list SDP gen), `pkg/assert/assert.go`.
- Codex review prompt: "Does the existing SDP builder handle codec-list ordering deterministically? If not, the priority assertion will be flaky."

## Per-Sub-Cycle Workflow

For each sub-cycle:
1. Implement the code + tests.
2. Run gates: `go vet ./...`, `golangci-lint run ./...`, `go test ./... -race`, `go test -tags integration ./... -race`. All must be green.
3. Engage codex review via the `review-cycle` agent with the sub-cycle's review prompt (above).
4. Address codex findings in additional commits on the same sub-cycle.
5. Signal user "sub-cycle #N complete, ready for review" — pause for user confirmation.
6. User commits + authorizes progression to next sub-cycle.

Originally: "no squash to main until all 9 land." Revised after sub-cycles #1+#2:
the partial body (sub-cycles #1+#2 + completeness + docs + test-coverage closure)
was squash-merged to main as `4d3d6c4` to unblock PEE scenario authors. Sub-cycles
#3-#9 ship in further squash-merges as they converge (one squash per converged
sub-cycle pair or triple, not one squash-per-cycle).

## Ship Target

`v0.1.21` once all 9 sub-cycles land + final codex pass converges
with zero BLOCKER and zero HIGH.

## Related

- `docs/plans/2026-05-22-v2-roadmap.md` §5 (original roadmap entry)
- `~/SBC_Certification_Test_Plan.md` §5 (assertion library), §11.3.5-6, §11.4.1, §11.4.3-4 (driving cert tests)
- `docs/plans/2026-05-23-cluster-2-prack-update.md` (workflow template for cluster-shape body of work)

---

## Implementation Status (2026-06-04)

### Shipped to main (`4d3d6c4`)

5 commits from `feat/cluster-5-media-diagnostics` (sub-cycles #1+#2 + completeness fix + docs refresh + 14-gap test coverage closure) squash-merged to main as `4d3d6c4`. Gates green at squash time: `go vet ./...`, `golangci-lint run ./...` (0 issues), `go test ./... -race`, `go test -tags integration ./... -race`. `pkg/media` coverage 94.9% → 99.1%.

| Phase | Commit | Scope |
|---|---|---|
| #1 RTCP type parsing | `9f28926` | `RTCPTypeCounts` struct (SR/RR/SDES/BYE/PLI/FIR/NACK/Other); per-source-SSRC tracking; `RawPacket` decode for PSFB/RTPFB feedback (diago v0.28.0 does not type-promote those); per-type tolerance in cross-leg matcher; non-vacuous observation gate |
| #2 Operator surface + cross-leg routing | `2a2e23a` | `rtcp_absent` (single-leg); `rtcp_terminated` (cross-leg); runner restructure to detect `IsCrossLegCheck` and route to `EvaluateCrossLegCheck` against the 2-participant pair; validate-time `media_assert_crossleg_arity` rule rejects malformed scenarios pre-run; check-name registrations in `validMediaChecks` |
| Completeness fix | `1c7197d` | `matchRTCPPassthrough` now only matches SR/RR (diago `writeRTCP` never constructs other types — caught by codex completeness review against committed state); `crossLegMediaChecks` dedup via `mediapkg.IsCrossLegCheck`; `expandBothParticipants` sorts for deterministic A↔B labeling; README check matrix updated; known-limitations section added |

### Codex Review Cycles

Five codex rounds against this body of work so far:
- Round 1 (in-progress review of sub-cycle #1): 1 BLOCKER + 2 HIGH + 1 MEDIUM + 1 LOW. All addressed before commit `9f28926`.
- Round 2 (in-progress review of sub-cycle #2): 1 HIGH + 1 MEDIUM + 2 LOW. All addressed before commit `2a2e23a`.
- Round 3 (completeness review against committed `9f28926` + `2a2e23a`): 1 HIGH (the structural defect in `matchRTCPPassthrough` that prior rounds missed because they reviewed in-progress trees, not committed state) + 1 MEDIUM (asymmetric §11.3.6 cells) + 3 LOW. HIGH and LOWs landed in `1c7197d`; MEDIUM documented as a known limitation, deferred.
- Round 4 (in-progress review of sub-cycle #3 on `feat/cluster-5-remainder`): 2 BLOCKER + 1 HIGH + 4 MEDIUM + 4 LOW. **BLOCKER 1** (SIP-over-TCP/TLS scenarios wrote fake-UDP SIP frames into pcap) — fixed by gating `captureSIPMessage` on UDP transport. **BLOCKER 2** (SRTP scenarios recorded decrypted RTP/RTCP as plaintext) — fixed by skipping RTP/RTCP capture when `d.cfg.SRTP != ""`; carry-over to sub-cycle #8 for encrypted-on-wire recording. **HIGH 1** (wildcard bind 0.0.0.0:NNNN → pcap shows source as 0.0.0.0) — documented in `pkg/endpoint/capture.go` package doc; real fix needs server-socket plumbing, deferred. **MEDIUM 1** (RTCP port = RTP+1 wrong for mux) — carry-over to sub-cycle #7. **MEDIUM 2** (race on `captureWriter` field) — fixed by switching to `atomic.Pointer[capture.Writer]`. **MEDIUM 3** (late SetCapture didn't rebuild observer chain) — fixed; SetCapture now mirrors SetRTPObserver's rebuild path. **MEDIUM 4** (auto-200 to matched-INVITE CANCEL missing) — documented; same gap as msgLog, no sipgo hook. **LOW 1** (defer-close in run.go) — fixed. **LOW 2/3** (SIP capture before transport send) — documented as intentional msgLog-symmetric semantic. **LOW 4** (`@capture` value validation) — kept as warning rather than fatal.
- Round 5 (in-progress review of sub-cycle #4 on `feat/cluster-5-remainder`): 1 HIGH + 2 MEDIUM + 3 LOW. **HIGH 1** (heuristic dynamic-PT DTMF detection false-positive surface) — reconciled at MEDIUM-documented for cluster-5 scope (cert scenarios use PT 101 with real telephone-event payloads; mixed-codec dynamic-PT collisions are out of scope). Hybrid SDP-plumbed-PT detection logged as carry-over for the case where a real cert scenario surfaces a collision. **MEDIUM 1** (packed multi-event payloads per RFC 4733 §2.5 were rejected) — fixed; `parseDTMFEvents` iterates 4-byte blocks. **MEDIUM 2** (no live diago integration test for DTMF) — added `TestDiago_DTMF_DetectedThroughObserver` in `pkg/endpoint/diago_dtmf_test.go`. **LOW 1** (timestamp-collision diagnostics) — deferred. **LOW 2** (R-bit rejection technically non-conformant per §2.3.1) — kept as heuristic discriminator with inline doc explaining intent. **LOW 3** (test cleanup) — fixed; renamed `TestOnRTPRead_DTMF_PTAboveDynamicRange_Rejected` to `_StaticAndOutOfRangePT_Rejected`, removed dead `_ = c`. Plan decision record added (heuristic vs SDP-plumbed PT trade-off).

Key takeaway from round 3 (carried into rounds 4 + 5): codex review against in-progress trees catches local diff defects but misses structural assumptions about the full wire-path behavior. Round 4 incorporated the completeness lens from the start and surfaced the TLS/SRTP false-data BLOCKERs. Round 5 caught the packed-payload spec gap and a missing integration test that the unit-only review trajectory would have shipped without. The per-sub-cycle convergence pattern is now the standard for #3-#9.

### Cert §11.3.6 Coverage (transcoding × trunk_rtcp matrix)

| Cell | (transcoding, trunk_rtcp) | Expected | Expressible today? |
|------|---------------------------|----------|--------------------|
| 1 | (off, yes) — passthrough | Same SSRC end-to-end on SR/RR | YES — `rtcp_passthrough` |
| 2 | (off, no) | Trunk silent; Teams leg silent | YES — `rtcp_absent` on both legs |
| 3 | (on, yes) — SBC terminates + regenerates | Both legs see RTCP, SSRCs disjoint | YES — `rtcp_terminated` |
| 4 | (on, no) | Trunk silent; SBC generates to Teams | YES — `rtcp_absent` on trunk leg + `rtcp_present` on Teams leg |

All four cells expressible. Asymmetric cells (passthrough one way, terminated the other) not expressible — see Known Limitations.

### Where to Pick Up

In progress: sub-cycle #3 (pcap export, `gopacket`) on `feat/cluster-5-remainder`. Independent of sub-cycles #1+#2 — no dependency edge. Largest standalone debugging-leverage deliverable in the cluster.

Design decisions for #3 (resolved 2026-06-04, codex round 4 confirmed):
- **Format**: pcap (libpcap, not pcapng). pcapng's per-interface metadata is wasted on synthetic frames; tshark/Wireshark read both; simpler is better.
- **LinkType**: `LINKTYPE_RAW` (101) — payload starts at the IPv4 header. No Ethernet framing (we're not on Ethernet).
- **One file per endpoint, per test** under `results/<test-name>/<endpoint>.pcap`. Each endpoint owns its own writer; no cross-endpoint mutex contention. Wireshark `mergecap` can combine when correlated view is needed.
- **API**: `pkg/capture` handles only UDP frame synthesis (`WriteUDP(srcIP, dstIP, srcPort, dstPort, payload, ts)`). Callers (endpoint wiring) marshal RTP/RTCP/SIP to bytes. Keeps the package decoupled from sip/rtp types.
- **Transport gate**: SIP capture only runs when `d.cfg.Transport` is empty or "udp" (case-insensitive). TLS/TCP scenarios produce no SIP frames in the pcap — better than misleading fake-UDP.
- **SRTP gate**: RTP/RTCP capture skipped when `d.cfg.SRTP != ""` so decrypted packets are never recorded as plaintext. Encrypted-on-wire capture is sub-cycle #8 work.
- **Annotation**: default = capture on; `%% @capture none` disables.

### Known Limitations (sub-cycle #3, codex round 4)

1. **Wildcard bind 0.0.0.0 records 0.0.0.0 as source IP** — sipmaid's standard bind is `0.0.0.0:NNNN`; the synthesized pcap frame shows source IP 0.0.0.0, consistent with the Via stamped on the wire but unhelpful for source-side filtering in Wireshark. Real fix requires querying the actual bound socket addr from sipgo's transport pool; deferred.
2. **SIP-over-TCP/TLS not captured** — see "Transport gate" above; cluster-5 cert scope is UDP-only for now.
3. **SDES-SRTP RTP/RTCP not captured** — see "SRTP gate"; sub-cycle #8 carry-over.
4. **RTCP port off-by-one when rtcp-mux is in effect** — pcap records RTCP on RTP+1; Wireshark dissects RTCP from payload regardless of port. Sub-cycle #7 carry-over.
5. **Auto-200 to matched-INVITE CANCEL missing from pcap** — sipgo's transaction layer auto-emits 200 OK to matched-INVITE CANCEL without calling a sipmaid handler. Same gap exists in msgLog; not fixable from sipmaid.
6. **SIP capture is optimistic (before transport send)** — failed sends leave ghost frames in the pcap. Symmetry with msgLog is intentional; a future cycle could thread post-send confirmation through both surfaces.

---

## E2E DUT smoke-suite coverage (post v0.1.22, 2026-06-08)

`e2e/tests/*.md` runs via `just -f e2e/justfile test` against an
opensips + rtpengine compose DUT. Maps to cert plan §6 test cells where
the cluster-5 primitives apply.

**Green (9/9 in the suite)** — these exercise cluster-5 work end-to-end
through the DUT:

| e2e test | Cert plan analog | Cluster-5 primitive exercised |
|---|---|---|
| `dut-basic-udp` | §11.3.x basic UDP call | dialog FSM (pre-cluster-5) |
| `dut-basic-tls` | §11.3.4 (`11340`) TLS handshake | dialog FSM + TLS state (pre-cluster-5) |
| `dut-cancel` | §11.5 (`11510`/`11520`) clean CANCEL flow | clean_cancel_flow (assertion #26) |
| `dut-media-anchored` | §11.3.x bidirectional audio | bidirectional + ssrc_stable (#9, #22) |
| `dut-options` | §11.11 OPTIONS handshake | OPTIONS (pre-cluster-5) |
| `dut-reinvite-hold` | §11.4.x hold/resume — re-INVITE only | dialog FSM updating phase (pre-cluster-5) |
| `dut-srtp-passthrough` | §11.3.x + §13.2 SDES SRTP | sdes_crypto + bidirectional under SRTP (#7) |
| `dut-topology-hiding` | §12.2/§12.3 topology hiding | dialog FSM + header rewrite verification |
| `dut-comfort-noise` | §11.4.4x (`1144x` CN mute) — send-side | **cluster-5 #5 cn_generated** |

**Parked (e2e/tests/*.md.pending)** — sound test design, blocked on
out-of-cluster-5 work:

| e2e test | Cert plan analog | Gap |
|---|---|---|
| `dut-dtmf-receive.md.pending` | §11.4.3 (`11431`) DTMF detection | No DTMF source in our test infrastructure. sipmaid doesn't generate DTMF (cluster-5 #4 scope: receive-side only). Resolution path: rtpengine NG-protocol `play DTMF` setup hook (~150-200 LOC + custom e2e binary registering the hook). Feasibility confirmed — rtpengine 14.0.1 in our DUT supports DTMF inject natively. |
| `dut-rtcp-mux.md.pending` | §11.3.69 / §112610 rtcp-mux | Real bug in cluster-5 #7 (scoped) shipped in v0.1.21: `rtcp_mux_negotiated` runner enrichment reads `endpoint.LastSentBody`/`LastReceivedBody` at evaluation time, but those are OVERWRITTEN by the subsequent ACK (no SDP). Need a sticky SDP-mux state on the endpoint that doesn't get clobbered by ACK. Also: 3s media window is too short for default RTCP interval (5s) to fire, so `rtcp_recv>0` gate fails even when SDP exchange was correct. SDP-echo half (`@assert.sdp.rtcp-mux present`) works fine — the test parks because the new media-level check needs the sticky-state fix. |

**Cluster-5 cert assertion coverage status** (per cert plan §5
26-assertion library, post v0.1.22):

- DONE (9): #7 sdes_crypto, #9 ssrc_stable, #10 rtcp_behavior, #13 dtmf_telephone_event (detection only — no sender), #14 comfort_noise (send-side; receive-side gap), #15 allow_header_for_transfer_method, #17 replaces_supported, #22 bidirectional_audio, #26 clean_cancel_flow.
- BLOCKED on cluster-5 work-in-flight: #8 srtp_secure (cluster-5 #8), #11 rtcp_mux (cluster-5 #7 wire-side, deferred), #12 hold_semantics (cluster-5 #6 SRTCP-during-hold, deferred), #14 receive-side CN (cluster-5 #9 codec-list extension, deferred).
- NOT in cluster-5 scope: #1-#6 (TLS/Contact/FQDN/cert/e164/record-route/X-MS-SBC), #16 refer_size_handling, #18 retry_after_failover, #19 options_to_three_dc, #20 session_timer_tolerated, #21 history_info_passthrough, #23-#24 ICE (Media Bypass), #25 488_on_misconfig. These need their own clusters (multi-FQDN, PKI fixture, etc.) per the v2 roadmap.
