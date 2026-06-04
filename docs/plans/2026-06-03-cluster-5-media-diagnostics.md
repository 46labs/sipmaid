# Cluster 5: Media Diagnostics + Cert Assertion Library

**Date:** 2026-06-03 (updated 2026-06-04 for sub-cycle #1+#2 + completeness ship)
**Status:** In progress — 2 of 9 sub-cycles shipped on branch
**Branch:** `feat/cluster-5-media-diagnostics`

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
| 1 | RTCP type parsing (SR / RR / SDES / BYE / PSFB / RTPFB) — replace counter-only with `pion/rtcp` type-aware parsing | #10 foundation | — | **SHIPPED** `9f28926` |
| 2 | `@assert.media.*` operator surface — expose current 8 checks + new RTCP-type checks + SDES SDP-shape as scenario-level annotations | #7, #9, #10 | 1 | **SHIPPED** `2a2e23a` + `1c7197d` (completeness fix) |
| 3 | pcap export (`gopacket`, libpcap format) — SIP + RTP + RTCP capture per-test under `results/<test>/capture.pcap` | roadmap D4, cross-cutting debug | — | not started |
| 4 | DTMF telephone-event (RFC 2833) — receive-side detect + event-code parse; track per-event log on Collector | #13 | — | not started |
| 5 | Comfort noise generation — extend the detect-only CN path to also send CN packets during silence windows | #14 | — | not started |
| 6 | SRTCP type-aware parsing — distinguish from SRTP, count separately, expose as `srtcp_recv` / `srtcp_sent` on Stats | #8 partial, #12 partial | 1 | not started |
| 7 | rtcp-mux transport validation — assert RTCP arrives on RTP port when peer offers mux; today only SDP-attribute is asserted | #11 | 1 | not started |
| 8 | SRTP-encryption verification — assert wire packets actually encrypted with SDES keys; negative: detect plain RTP when SRTP was negotiated | #8 | — | not started |
| 9 | Codec edges — PCMA (A-law) decode parity with µ-law; codec-list configuration on scenario SDP; codec-priority assertion | roadmap B4 | — | not started |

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

### #5 Comfort noise generation

- Extend the RTP send path to emit CN (PT 13) packets at a configurable interval during silence windows.
- Silence detection: when no audio frame is queued for >N ms, transition to CN-send mode.
- Configurable per-scenario via `@media.send_cn true/false` annotation.
- Tests: scenario sends nothing for 1s, asserts `cn_recv > 0` on peer.
- Files: `pkg/endpoint/diago.go` or `pkg/media/` send path (verify current send path), `pkg/parser/parser.go`.
- Codex review prompt: "Does CN generation race the audio-frame queue when audio resumes? Confirm the transition from CN-send back to audio-send is clean and doesn't drop the first audio frame."

### #6 SRTCP type-aware parsing

- Distinguish SRTCP packets from SRTP packets at receive time (SRTCP has the E-flag at byte 8 + index; both arrive on the same socket unless rtcp-mux=false).
- Decrypt SRTCP using the negotiated SDES keys (already present in pion/srtp's Context).
- Parse the inner RTCP per #1; expose `srtcp_recv` / `srtcp_sent` separately on Stats.
- Tests: SRTP-enabled scenario asserts `srtcp_recv > 0` during hold (which is also exercised by #8 SRTP verification).
- Files: `pkg/media/collector.go`, possibly new helper in `pkg/endpoint/`.
- Codex review prompt: "Does the SRTCP parse path correctly handle the SRTCP_E flag and not double-count when rtcp-mux is in effect?"

### #7 rtcp-mux transport validation

- Today: scenario asserts `a=rtcp-mux` is present in SDP via `@assert.sdp rtcp-mux present`.
- Add: on the wire, assert RTCP packets actually arrive on the RTP port (not the +1 port) when mux is negotiated.
- New check `@assert.media.rtcp_mux_honored`: passes if RTCP packets observed AND all arrived on the RTP port; fails if any RTCP arrived on the +1 port.
- Tests: integration test with mux=true scenario, verify check passes; same with mux=false, verify RTCP arrives on +1.
- Files: `pkg/media/collector.go` (track arrival port), `pkg/media/evaluate.go`.
- Codex review prompt: "How does the collector know the 'RTP port' vs 'RTP+1 port'? Likely needs the endpoint's local RTP port passed in at Collector construction."

### #8 SRTP-encryption verification

- New check `@assert.media.srtp_secure`: verifies each inbound RTP packet was actually SRTP-encrypted (i.e., the unprotected payload differs from the protected payload, OR successful decryption with the negotiated key).
- Negative path: if SDP negotiated SRTP but an inbound packet decrypts as plain RTP, fire `EventSrtpViolation` on the dialog event log.
- Tests: SRTP scenario passes; manual negative fixture (force-disable SRTP on one side post-SDP) fires the violation.
- Files: `pkg/endpoint/diago.go` RTP receive path, `pkg/dialog/state.go` new event, `pkg/media/evaluate.go`.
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

No squash-merge to main until ALL 9 sub-cycles land; then one squash-merge per the cluster-2 pattern.

## Ship Target

`v0.1.21` once all 9 sub-cycles land + final codex pass converges
with zero BLOCKER and zero HIGH.

## Related

- `docs/plans/2026-05-22-v2-roadmap.md` §5 (original roadmap entry)
- `~/SBC_Certification_Test_Plan.md` §5 (assertion library), §11.3.5-6, §11.4.1, §11.4.3-4 (driving cert tests)
- `docs/plans/2026-05-23-cluster-2-prack-update.md` (workflow template for cluster-shape body of work)

---

## Implementation Status (2026-06-04)

### Shipped on `feat/cluster-5-media-diagnostics`

3 commits between `9f28926` and `1c7197d`. Branch not pushed; squash-merge
to main planned after all 9 sub-cycles land. Gates green: `go vet ./...`,
`golangci-lint run ./...` (0 issues), `go test ./... -race`, `go test
-tags integration ./... -race`.

| Phase | Commit | Scope |
|---|---|---|
| #1 RTCP type parsing | `9f28926` | `RTCPTypeCounts` struct (SR/RR/SDES/BYE/PLI/FIR/NACK/Other); per-source-SSRC tracking; `RawPacket` decode for PSFB/RTPFB feedback (diago v0.28.0 does not type-promote those); per-type tolerance in cross-leg matcher; non-vacuous observation gate |
| #2 Operator surface + cross-leg routing | `2a2e23a` | `rtcp_absent` (single-leg); `rtcp_terminated` (cross-leg); runner restructure to detect `IsCrossLegCheck` and route to `EvaluateCrossLegCheck` against the 2-participant pair; validate-time `media_assert_crossleg_arity` rule rejects malformed scenarios pre-run; check-name registrations in `validMediaChecks` |
| Completeness fix | `1c7197d` | `matchRTCPPassthrough` now only matches SR/RR (diago `writeRTCP` never constructs other types — caught by codex completeness review against committed state); `crossLegMediaChecks` dedup via `mediapkg.IsCrossLegCheck`; `expandBothParticipants` sorts for deterministic A↔B labeling; README check matrix updated; known-limitations section added |

### Codex Review Cycles

Three codex rounds against this branch so far:
- Round 1 (in-progress review of sub-cycle #1): 1 BLOCKER + 2 HIGH + 1 MEDIUM + 1 LOW. All addressed before commit `9f28926`.
- Round 2 (in-progress review of sub-cycle #2): 1 HIGH + 1 MEDIUM + 2 LOW. All addressed before commit `2a2e23a`.
- Round 3 (completeness review against committed `9f28926` + `2a2e23a`): 1 HIGH (the structural defect in `matchRTCPPassthrough` that prior rounds missed because they reviewed in-progress trees, not committed state) + 1 MEDIUM (asymmetric §11.3.6 cells) + 3 LOW. HIGH and LOWs landed in `1c7197d`; MEDIUM documented as a known limitation, deferred.

Key takeaway from round 3: the per-sub-cycle convergence pass — codex review against the committed state, not just the in-progress diff — catches structural assumptions that the in-progress review misses because the in-progress review reasons about the diff in isolation, not against the full wire-path behavior. Adopted as the standard pattern for sub-cycles #3-9.

### Cert §11.3.6 Coverage (transcoding × trunk_rtcp matrix)

| Cell | (transcoding, trunk_rtcp) | Expected | Expressible today? |
|------|---------------------------|----------|--------------------|
| 1 | (off, yes) — passthrough | Same SSRC end-to-end on SR/RR | YES — `rtcp_passthrough` |
| 2 | (off, no) | Trunk silent; Teams leg silent | YES — `rtcp_absent` on both legs |
| 3 | (on, yes) — SBC terminates + regenerates | Both legs see RTCP, SSRCs disjoint | YES — `rtcp_terminated` |
| 4 | (on, no) | Trunk silent; SBC generates to Teams | YES — `rtcp_absent` on trunk leg + `rtcp_present` on Teams leg |

All four cells expressible. Asymmetric cells (passthrough one way, terminated the other) not expressible — see Known Limitations.

### Where to Pick Up

Next: sub-cycle #3 (pcap export, `gopacket`). Independent of sub-cycles
#1+#2 — no dependency edge. Largest standalone debugging-leverage
deliverable in the cluster.
