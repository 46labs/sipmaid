# e2e Test Suite

Scenarios that prove sipmaid drives SIP and RTP correctly against the DUT
this repo ships: opensips + rtpengine, from `e2e/compose.yaml`. Run them
with `just -f e2e/justfile test`, which brings the DUT up if it is not
already running.

These tests are about **sipmaid**. They cover the framework's own
behavior — signaling flows, SDP offer/answer, media anchoring, transport,
forking, teardown — not any downstream product's certification
obligations. Certification coverage for a specific SBC belongs in that
product's repository, against that product's DUT.

## Rules

- Every file in here passes. `just -f e2e/justfile test` globs `*.md` and
  must exit 0.
- No `.pending` and no `.stub`. A scenario sipmaid cannot drive, or one
  that does not pass, does not live here. Fix it, or leave it out.
- One naming scheme: `dut-<behavior>.md`. The `ng911-*` pair keeps its
  prefix because those scenarios are about multipart body handling
  (RFC 6442 location conveyance) rather than a DUT behavior.

## Lanes

| Lane | Command | Contents |
|---|---|---|
| Smoke | `just -f e2e/justfile test` | this directory, every file green |
| Long | `just -f e2e/justfile long` | `e2e/long/` — multi-minute dialogs kept out of the per-commit run |
| Bench | `just -f e2e/justfile bench` | `e2e/bench/` — load/CPS regression cases |
| Resilience | `just -f e2e/justfile resilience` | `e2e/resilience/` — DUT restart and recovery, behind a compose profile |

## Coverage

| Area | Scenarios |
|---|---|
| Basic call, transports | `dut-basic-udp`, `dut-basic-tls`, `dut-basic-wss` (browser-style UAC: Origin, Via WSS, digest on the INVITE, in-dialog BYE back over the client's connection) |
| Browser path (WSS, digest) | `dut-wss-register`, `dut-wss-register-rejected`, `dut-wss-register-other-aor`, `dut-wss-register-wrong-header`, `dut-wss-invite-auth` (forged identity stripped, REFER refused) |
| WebRTC media | `dut-webrtc-media-udp` (ICE, DTLS-SRTP, rtcp-mux from a UDP UAC, rtpengine terminates toward plain RTP), `dut-webrtc-wss` (the whole browser path: WSS, digest, WebRTC media, far-end BYE over the WebSocket), `dut-webrtc-opus` (Opus-only browser offer transcoded to G.711 both ways), `dut-webrtc-dtmf` (RFC 4733 digits from the browser side reach the UAS), `dut-webrtc-video` (a bundled receive-only video section offered beside the audio is declined with port 0 end to end) |
| SDP offer/answer | `dut-delayed-offer` (offer in the 2xx, answer in the ACK), `dut-reinvite-delayed-offer` (bodyless re-INVITE, anchored, codec change), `dut-ack-sdp-stripped` (SDP in an ACK that answers no offer), `dut-delayed-offer-early-media` (an unreliable 183 previews the delayed offer), `dut-reinvite-hold` |
| Media | `dut-media-anchored`, `dut-comfort-noise`, `dut-rtcp-mux`, `dut-srtp-passthrough` |
| Forking | `dut-fork-invite-multi-180`, `dut-fork-480-disconnect` |
| Teardown | `dut-cancel`, `dut-cancel-inbound-before-answer`, `dut-cancel-outbound-before-answer`, `dut-bye-inbound-connected` |
| Topology, OPTIONS | `dut-topology-hiding`, `dut-options` |
| Identity | `dut-anonymous-from` (anonymous From, `P-Asserted-Identity` and `Privacy` forwarded, BYE keeps the dialog's From) |
| Multipart bodies | `ng911-pidf-passthrough`, `ng911-duplicate-sdp-part` |

## Adding a scenario

1. Write it as a Mermaid sequence diagram in a `.md` file here; see
   `README.md` in the repo root for the annotation vocabulary. (Avoid the
   literal diagram keyword in prose files: the runner treats any `.md`
   containing it as a scenario, so a README that mentions it fails the
   suite instead of being skipped.)
2. `sipmaid validate e2e/tests/<file>.md` to confirm it parses.
3. Run it against the DUT. It goes in only when it is green, and it stays
   green in a full-suite run (order independence, no flake).
