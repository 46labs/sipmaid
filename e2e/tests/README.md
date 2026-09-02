# e2e Test Suite — Extension Taxonomy

This directory holds two independent things:

1. **Framework smoke tests** (`dut-*.md`) — prove sipmaid drives SIP/RTP correctly against an opensips + rtpengine DUT. Runs on every `just -f e2e/justfile test`. Must pass green.
2. **MS Teams DR SBC cert coverage** (`cert-<ID>-*.md*`) — one file per cert plan §6 cell (see `~/SBC_Certification_Test_Plan.md`). Serves as sipmaid's authoritative record of what the cert plan demands and how sipmaid's DSL would express each cell. The actual cert run against **mediabridge** lives in the pee repo — files here are templates/definitions, not the live cert harness.

## Three-state extension convention

The `just -f e2e/justfile test` recipe globs `*.md` — so anything with a suffix past `.md` is skipped by the runner. That gives us three states:

| Extension | Meaning | Runner picks up? |
|---|---|---|
| **`.md`** | Implemented in sipmaid AND passing against the DUT | ✅ yes |
| **`.md.pending`** | Implemented in sipmaid (framework supports the scenario), currently NOT passing. Blocked on a fixture, config tweak, timing tune, code bug, or a `long_running` lane. Framework can express and execute; the pass just isn't green yet. | ❌ skipped |
| **`.md.stub`** | Sipmaid does NOT yet support one or more primitives this cell needs (a new operator, a fixture that doesn't exist, a class of DUT behavior we can't drive). The file documents the intended scenario **shape** for coverage tracking + future implementation guidance. | ❌ skipped |

**No `.pending` files exist in sipmaid for cert scenarios that logically belong in pee** — those cert tests target mediabridge as the DUT and live in `pee/e2e/sip/tests/` (their `.pending` there means "test drafted for mediabridge but not yet green").

## Promoting between states

- **`.stub` → `.pending`**: the framework primitive lands. Rename the file, fill in the sequence body, re-run `sipmaid validate` to confirm parse.
- **`.pending` → `.md`**: run against the DUT; when it goes green end-to-end, rename to `.md`. Verify it stays green across a `just -f e2e/justfile test` full-suite run (order-independence, no flake).
- **`.md` → `.md.pending`**: only if a real regression is caught and the fix is not immediate. The extension change lets the suite stay green while the bug is triaged.

## Current state (2026-08-10)

| Bucket | Count | Notes |
|---|---|---|
| `dut-*.md` (framework smoke) | 10 | passing green |
| `dut-*.md.pending` | 3 | `dut-delayed-offer` — the framework drives RFC 6337 pattern 2 (bodyless INVITE, offer in the 2xx, answer in the ACK) as of the `@sdp.mode delayed` work; the opensips DUT rejects a bodyless INVITE, so this cell cannot go green here. Tracked by [46labs/pee#706](https://github.com/46labs/pee/issues/706). Also `dut-dtmf-receive` and `dut-rtcp-mux` — the pre-cert-naming drafts. Retained on purpose alongside their `cert-*` cert-ID-mapped counterparts (`cert-11431` and `cert-11369`/`cert-112610` respectively). The `dut-*` variants carry the original exploratory context (DUT-facing framing, blocker breadcrumbs from the cluster-5 gap investigation); the `cert-*` variants carry the cert cell mapping. Both remain part of the coverage record. |
| `cert-*.md` (supported + passing cert cells) | 15 here, +1 in `e2e/long/` | `cert-11443` is 3 minutes, so it lives in the long lane rather than the per-commit suite. **Passing ≠ fully asserted** — see below. |
| `cert-*.md.pending` | 26 | framework supports; needs fixture/cfg/timing/long_running lane |
| `cert-*.md.stub` | 37 | framework lacks a primitive |
| **Total cert cells tracked** | **79** | out of 79 in cert §6 (excluding `112000` manual doc gate) |

## Passing is not the same as covered

A `.md` cert cell means the scenario runs green against the DUT. It does **not**
guarantee the cell asserts everything cert §6 demands of it. Some promoted cells
prove the message flow and assert little or nothing about content —
`cert-11570` runs the full DND fork sequence with zero assertions, for instance.

Those carry a `%% COVERAGE:` note naming what is still unasserted. Treat a green
cert cell as "the flow is correct", and read its COVERAGE note before counting it
toward certification readiness. A cell with no COVERAGE note asserts its cert
requirements.

Do not demote a passing cell to `.pending` for this reason — `.pending` means it
does not pass. Sharpen the assertions instead, then delete the note.

## Reading a `.stub` or `.pending` file

Each file's `%% @description` line names the cert §, cell ID, priority, and library item numbers (`library-N` maps to cert §5 assertion #N). The body carries an inline `%% PENDING:` comment enumerating the exact blocker(s) — fixture name, missing operator, DUT capability, or code bug. Follow those breadcrumbs when promoting.

## Common blocker classes

- **DTMF source fixture** — rtpengine NG-protocol `play_dtmf` setup hook (feasibility confirmed; not built). Affects `cert-11431/32/33/34`, `cert-11813/14`, `cert-11101`.
- **PKI fixture** — cert authority + SAN-matching leaves for `assert_contact_matches_cert`. Cluster-5 explicitly OUT of scope; belongs to its own cluster.
- **Multi-FQDN proxy persona** — three-listener sipgo setup for `cert-11111-14`. Belongs to its own cluster.
- **IVR / voicemail / AA / MOH responder** — a small responder fixture with scriptable prompts + DTMF handling. Affects `cert-11432/33/34`, `cert-11620`, `cert-11813/14`, `cert-11101/02`.
- **Conference focus-mixer** — no primitive in sipmaid for the 3+ leg conference topology; belongs to its own cluster. Affects `cert-11910-50`.
- **Attended-transfer choreography** — multi-dialog scenarios with three participants and dialog-switching are partially supported; needs polish. Affects `cert-11713-15`, `cert-11721-24`.
- **E.164/CLID rewriting** — `@assert.request_uri` operator + opensips DR config. Affects `cert-11331/32/33`, indirectly `cert-11811`.
- **TLS version assertion** — verify `@assert.tls.version` matcher exists and works for a `>= 1.2` comparison. Affects `cert-11340`.
- **X-MS-SBC header emit** — opensips must add `X-MS-SBC: Vendor/Model/Version` on OPTIONS + INVITE. Affects `cert-11121`.
- **`long_running` lane** — nightly CI lane not part of per-commit suite. Affects `cert-11413-16`, `cert-114110/11`, `cert-11444/45`.
- **Sticky SDP-mux state bug** — cluster-5 #7 v0.1.21 shipped with `LastSentBody`/`LastReceivedBody` ACK-overwrite; blocks `rtcp_mux_negotiated`. Fix documented in the cluster-5 plan. Affects `dut-rtcp-mux`, `cert-112610`.

## The pee counterpart

pee's `e2e/sip/tests/` mirrors this directory but with mediabridge as the DUT. When a cell here is `.stub` (framework blocked), pee can't drive it either. When a cell here is `.pending` (framework supports, sipmaid's opensips DUT doesn't fully cover the cert-specific behavior), pee's copy of the same cell may already pass because mediabridge implements what opensips doesn't. Coverage tracking on both sides is independent but reads from the same cert plan.
