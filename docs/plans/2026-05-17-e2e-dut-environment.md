# E2E DUT environment — implementation plan

> **Resume here (as of 2026-05-22):**
> - Tasks 1–13 complete (checkboxes marked `[x]`). DUT stack is running via `docker compose -f e2e/compose.yaml up -d --wait`; verify with `docker compose -f e2e/compose.yaml ps` (both services should report `healthy`).
> - **Next: Task 14 — full-suite pass + `justfile` UX polish**. All 8 scenarios pass individually; Task 14 wraps them under `just test`.
> - **Tasks 12-13 gotchas:** `@media.verify` MUST be set for the receiver-side observer to count packets — without it, `recv_pkts=0` even though the OS socket receives. `@media.play` only plays from `step.From`; sipmaid v2 has no syntax for both-side simultaneous play, so `bidirectional` assertions cannot pass with a single media step. Use one-way assertions like `@assert.media UAS ssrc_stable` or `@assert.media UAS srtp=sdes` instead.
> - **Task 11 lessons:** opensips tls_mgm per-domain param syntax is `[domain_name]value` in a single string (NOT `"[domain]"` as separate arg, NOT `name[domain]` as the param name). wolfSSL method strings use underscore (`TLSv1_2`, not `TLSv1.2`), no `+` suffix; range is `TLSv1_2-TLSv1_3`. Server and client domains MUST have distinct names because `set_domain_attr` searches server_domains first. There is no `tls_library` modparam in opensips 3.6 — library selection is by which `tls_*.so` is loaded. Transport-aware dispatch uses `$(socket_in(proto))`, NOT `proto == TLS` (bare keyword) or `$Rp` (not a valid pvar).
> - **10 rounds of sipmaid v2 source fixes closed during the Task 10 cycle** (each with codex sign-off, all committed): re-INVITE construction, audit-error surfacing, dialog.NewState auto-init, cleanupDialogs gating, render result.Error in markdown, defensive-copy accessors, directional TLS state split, name-based-role removal, TLS cert caching, dialog FSM event wiring, CANCEL construction per RFC 3261 §9.1, and CANCEL/non-2xx-ACK observability.
> - **Sipmaid v2 source changes (Task 9):** `pkg/endpoint/diago.go:378` was `inDialog := ds.Established && method != sip.INVITE` — the `&& method != sip.INVITE` exclusion blocked re-INVITE construction (no To-tag, no Route, fresh Call-ID). Dropped to `inDialog := ds.Established`. Also `run.go:309` now prints `result.Error` after the Console output so audit failures (like the canonical "expected N messages, got N+1") are visible without source-diving. These are tracked-file changes — per user direction, the throw-away `e2e/` work doesn't commit, but the sipmaid fixes are real and stay.
> - **Re-INVITE convention discovered:** opensips DOES emit a `DUT-->>UAC: 100 Trying` for re-INVITEs when they're properly recognized as in-dialog (`topology_hiding_match()` succeeds). Earlier sessions that saw "no 100 Trying on re-INVITE" were observing the broken pre-fix path where the re-INVITE failed `has_totag()` and got 404'd before any provisional could be emitted. With the diago fix, the re-INVITE flows correctly and the 100 Trying step IS expected in the test.
> - **opensips cfg now includes `force_dialog=1`** on the topology_hiding modparam (line 24). Added during Task 9 diagnosis; matches the plan's Task 7 step 3 anticipated fix.
> - Every INVITE-based test follows two conventions established in Task 7: phone-number identities via `@header From-User: +1...` / `@header To-User: +1...`, and an explicit `DUT-->>UAC: 100 Trying` step right after `UAC->>DUT: INVITE` (opensips auto-emits the provisional; sipmaid's audit fails without the step).
> - Task 8 added a third convention: header assertions attach to the **preceding** step (`pkg/parser/parser.go:96`) and evaluate against the receiver's `LastReceivedHeaders` — place `%% @assert.header` lines *after* the step whose received message you want to inspect, not before.
> - opensips emits its bind literal (`0.0.0.0`) in Via/Contact unless `advertised_address` is set — for this loopback DUT we intentionally leave it bare and assert on rewriting semantics (the DUT `:5060` port appears, UAC `:15060` is gone, `did=` Contact parameter and `SIPMAID_` Call-ID prefix appear) rather than on a specific advertised IP.
> - opensips dispatch uses inline R-URI matching (`if ($rU =~ "^\+1") { $rd = "127.0.0.1"; $rp = 15062; }`) — not the drouting module. The drouting setup was abandoned mid-execution due to db_text format quirks; details in the spec's `## Decisions` table.
> - One sipmaid-side observation remains documented but NOT fixed (not a blocker): `runner.cleanupDialogs()` sends a follow-up BYE from every endpoint that can occasionally add unaccounted-for messages. (The previously-flagged `result.Error` gap was fixed in `run.go` during Task 9.)
> - **Commit posture has partially shifted** (see `## Commit posture` below): the `e2e/` tree stays gitignored (throw-away), but the Task 9 cycle introduced real sipmaid v2 fixes (`pkg/endpoint/diago.go`, `run.go`) and committed the plan/spec docs themselves. `git status` after Task 9 should show only Task 10+ work in progress, not the Task 9 deltas.

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Stand up a static opensips + rtpengine DUT in Docker that sipmaid v2 can drive end-to-end, validating signaling forwarding, topology hiding, TLS, media anchoring, SDES, and CANCEL teardown.

**Architecture:** Two host-net containers (opensips, rtpengine), driven by one `just test` recipe, exercised by 8 Mermaid `.md` scenarios under `e2e/tests/`. Stateful proxy with `topology_hiding("UC")` and rtpengine media anchor; opensips binds on `0.0.0.0` (rtpengine on `127.0.0.1`); tests target `127.0.0.1` over loopback. Whole tree under `e2e/` is gitignored.

**Tech Stack:** Docker Compose (host networking), opensips 3.6.4 (wolfSSL build), rtpengine mr14, sipsak (SIP healthcheck), just (task runner), sipmaid (test driver).

**Commit posture:** The `e2e/` tree (containing compose.yaml, opensips cfg, rtpengine cfg, tests) stays gitignored — throw-away validation infrastructure that doesn't ship. Three categories DO commit:

1. **`.gitignore`** — adds the `e2e/` and `results/` ignore rules.
2. **Plan and spec docs** under `docs/plans/` and `docs/specs/` — design records committed per the global "Specs are living decision records, not throwaway artifacts" rule.
3. **Real sipmaid v2 source fixes** discovered while exercising the DUT. As of Task 9: `pkg/endpoint/diago.go` (re-INVITE construction on established dialog, was incorrectly excluded) and `run.go` (surface `result.Error` so audit failures are visible in the test output). Future tasks may add more source fixes; each one is its own focused commit, not bundled with the e2e work.

Run `git status --short` checkpoints — once Task 9 commits land, the working tree should be clean except for in-progress Task 10+ source changes (if any). No paths under `e2e/` should ever appear — the gitignore rule covers them.

---

## File structure

All new files under `e2e/`. Existing tracked files modified: `.gitignore` (two ignore rules added) plus the sipmaid v2 source fixes documented in the `## Commit posture` section above.

```
sipmaid/
├── .gitignore                                 # add 'e2e/' line
└── e2e/                                       # entire tree gitignored
    ├── justfile                               # single recipe: test [pattern]
    ├── compose.yaml                           # opensips + rtpengine, host net
    ├── opensips/
    │   ├── Dockerfile                         # base image + sipsak layer
    │   ├── opensips.cfg                       # stateful proxy + TH + rtpengine
    │   └── entrypoint.sh                      # self-signed RSA cert + exec opensips
    ├── rtpengine/
    │   └── rtpengine.conf                     # interface=127.0.0.1, 30000-30099
    └── tests/
        ├── dut-options.md
        ├── dut-basic-udp.md
        ├── dut-topology-hiding.md
        ├── dut-reinvite-hold.md
        ├── dut-cancel.md
        ├── dut-basic-tls.md
        ├── dut-media-anchored.md
        └── dut-srtp-passthrough.md
```

Each file has one responsibility:
- `compose.yaml`: service definitions, networking, healthchecks, dependencies
- `opensips.cfg`: SIP routing logic only
- `entrypoint.sh`: cert provisioning and opensips startup
- `Dockerfile`: image composition (base + sipsak)
- `rtpengine.conf`: rtpengine runtime knobs only
- `justfile`: developer-facing entry points
- Each `.md`: one validated scenario

## Task summary

| # | Task | Validates |
|---|---|---|
| 1 | Skeleton — `e2e/` tree, `.gitignore`, empty placeholders | repo posture clean |
| 2 | rtpengine config and standalone bring-up | rtpengine binds, NG control responds |
| 3 | opensips Dockerfile + minimum cfg (OPTIONS short-circuit) | image builds, opensips boots |
| 4 | compose.yaml with healthchecks | `up --wait` returns green |
| 5 | `dut-options.md` scenario passes | wiring is sound; first sipmaid → DUT round-trip works |
| 6 | Full INVITE routing path (record_route, dialog, TH, rtpengine) | opensips reloads clean |
| 7 | `dut-basic-udp.md` passes | end-to-end forwarding + dialog tracking |
| 8 | `dut-topology-hiding.md` passes | UC flags hide Vias, rewrite Contact, prefix Call-IDs |
| 9 | `dut-reinvite-hold.md` passes | `topology_hiding_match` handles sequential requests |
| 10 | `dut-cancel.md` passes | `failure_route` cleans rtpengine on 487 |
| 11 | TLS listener + cert entrypoint + `dut-basic-tls.md` passes | wolfSSL handshake on both legs |
| 12 | `dut-media-anchored.md` passes | RTP through rtpengine, SSRC rewrite, RTCP visible |
| 13 | `dut-srtp-passthrough.md` passes | SDES survives traversal |
| 14 | Full-suite pass + justfile UX polish | `just test` runs everything green |

Tasks 1–4 are setup. Task 5 is the first end-to-end loop and unblocks everything after. Tasks 6–10 build the routing layer in slices, each validated by one new scenario. Tasks 11–13 layer in TLS and media. Task 14 closes out.

---

## Task 1: Skeleton

**Files:**
- Modify: `.gitignore`
- Create: `e2e/` directory
- Create: `e2e/justfile` (stub)
- Create: `e2e/compose.yaml` (stub)
- Create: `e2e/opensips/.keep`, `e2e/rtpengine/.keep`, `e2e/tests/.keep`

- [x] **Step 1: Append `e2e/` to `.gitignore`**

```bash
echo "" >> .gitignore
echo "# e2e DUT environment — local-only, not committed" >> .gitignore
echo "e2e/" >> .gitignore
```

- [x] **Step 2: Verify gitignore takes effect**

Run: `mkdir -p e2e && git check-ignore e2e/anything`
Expected output: `e2e/anything` (proving the rule matches)

- [x] **Step 3: Create directory skeleton**

```bash
mkdir -p e2e/opensips e2e/rtpengine e2e/tests
touch e2e/opensips/.keep e2e/rtpengine/.keep e2e/tests/.keep
```

- [x] **Step 4: Write the stub justfile**

Create `e2e/justfile`:

```just
# sipmaid e2e DUT recipes — gitignored, local-only
# Run from the repo root: `just -f e2e/justfile test`

set shell := ["bash", "-cu"]

# Default: list recipes
default:
    @just -f e2e/justfile --list

# Tear the DUT down explicitly
down:
    docker compose -f e2e/compose.yaml down -v
```

- [x] **Step 5: Write the stub compose.yaml**

Create `e2e/compose.yaml`:

```yaml
name: sipmaid-dut

services:
  placeholder:
    image: alpine:3.20
    command: ["true"]
```

- [x] **Step 6: Verify everything is ignored**

Run: `git status --short`
Expected: no entries containing `e2e/` (no `e2e/justfile`, no `e2e/compose.yaml`, etc.). The only tracked-file modification should be `.gitignore`. Untracked `docs/specs/` and `docs/plans/` entries are expected — they're the design doc and this plan, written but not committed.

- [x] **Step 7: Checkpoint — do not commit**

Per user instruction, leave `.gitignore` modified in the working tree. Move to Task 2.

---

## Task 2: rtpengine standalone

**Files:**
- Create: `e2e/rtpengine/rtpengine.conf`

- [x] **Step 1: Write `e2e/rtpengine/rtpengine.conf`**

```ini
[rtpengine]
interface=127.0.0.1
listen-ng=127.0.0.1:2223
port-min=30000
port-max=30099
foreground=true
log-level=5
delete-delay=0
recording-dir=/rec
recording-method=pcap
recording-format=eth

# Note: stderr logging is enabled via the --log-stderr CLI flag in compose.yaml,
# not via an INI option. The 46labs rtpengine image defaults to syslog, which
# silently drops messages when /dev/log isn't mounted into the container.
```

- [x] **Step 2: Pull the rtpengine image once**

Run: `docker pull ghcr.io/46labs/rtpengine:latest-14`
Expected: image present locally; no errors.

- [x] **Step 3: Start rtpengine standalone (foreground, abort after probe)**

Run:
```bash
docker run --rm -d --name sipmaid-dut-rtpengine-probe \
  --network host \
  -v "$(pwd)/e2e/rtpengine/rtpengine.conf:/etc/rtpengine/rtpengine.conf:ro" \
  --entrypoint /usr/bin/rtpengine \
  ghcr.io/46labs/rtpengine:latest-14 \
  --log-stderr --config-file=/etc/rtpengine/rtpengine.conf
```
Expected: container ID printed. The `--entrypoint` override is required because the 46labs image's default ENTRYPOINT is `/bin/bash`. The `--log-stderr` flag routes logs to docker (config-file `log-stderr=true` doesn't take effect for this image).

- [x] **Step 4: Probe NG control port**

Run: `sleep 1 && ss -lnu | grep ':2223 '`
Expected: one line showing UDP listener on `127.0.0.1:2223` (or `*:2223` — host net).

- [x] **Step 5: Probe media port range**

Run: `docker logs sipmaid-dut-rtpengine-probe 2>&1 | tail -20`
Expected: log lines mentioning "interface 127.0.0.1", port range "30000 - 30099", and no errors. If startup errors mention `kernel module` or `/proc/rtpengine`, that's fine — userspace forwarding is the fallback and works for our tests.

- [x] **Step 6: Stop probe container**

Run: `docker stop sipmaid-dut-rtpengine-probe`
Expected: container ID echoed; gone from `docker ps`.

- [x] **Step 7: Checkpoint**

`git status --short` shows `.gitignore` as the only tracked-file modification, plus untracked `docs/specs/` and `docs/plans/` entries (intentional — both files are written but not committed per user direction). No `e2e/` paths should appear — the `e2e/` line in `.gitignore` covers them. Move to Task 3.

---

## Task 3: opensips image + minimum cfg

**Files:**
- Create: `e2e/opensips/Dockerfile` (already copied from `~/.local/dev/pee` `origin/feat/multiarch:opensips/Dockerfile` — from-source build of opensips 3.6 with default modules, `proto_tls`, `tls_wolfssl`, plus runtime `sipsak`/`tcpdump`/`ngrep`)
- Create: `e2e/opensips/opensips.cfg` (minimum — UDP only, OPTIONS reply, no proxying yet)
- Create: `e2e/opensips/entrypoint.sh` (stub — exec opensips, cert generation deferred to Task 11)

**Why from-source:** the apt-packaged `opensips/opensips:3.6` image (and its `pee/opensips` derivative) does NOT ship `proto_udp.so` — it's missing from the upstream apt packaging. Building from source via the multiarch Dockerfile gives us the full default module set (UDP, TCP, dialog, tm, rr, topology_hiding, rtpengine, etc.) plus the opt-in TLS modules.

- [x] **Step 1: Verify the Dockerfile is present**

Run: `head -3 e2e/opensips/Dockerfile`
Expected: a `# Multi-arch OpenSIPS build` comment. If missing, copy from `~/.local/dev/pee` branch `feat/multiarch`:
```bash
git -C ~/.local/dev/pee show origin/feat/multiarch:opensips/Dockerfile > e2e/opensips/Dockerfile
```

- [x] **Step 2: Write minimum `e2e/opensips/opensips.cfg`**

```opensips
stderror_enabled=yes
log_level=3
udp_workers=2
auto_aliases=no

socket=udp:0.0.0.0:5060

mpath="/usr/lib/opensips/modules/"

loadmodule "proto_udp.so"
loadmodule "signaling.so"
loadmodule "sl.so"
loadmodule "tm.so"
loadmodule "sipmsgops.so"
loadmodule "maxfwd.so"

route {
    if (!mf_process_maxfwd_header(10)) {
        sl_send_reply(483, "Too Many Hops");
        exit;
    }

    # OPTIONS short-circuit: any OPTIONS gets 200 OK from us directly.
    # In a closed-loop test DUT we never forward OPTIONS to a third party,
    # so an is_myself() guard isn't needed and avoids auto_aliases/0.0.0.0
    # reverse-resolution gotchas with host networking.
    if (is_method("OPTIONS")) {
        sl_send_reply(200, "OK");
        exit;
    }

    sl_send_reply(405, "Method Not Allowed");
}
```

Notes:
- `stderror_enabled=yes` is the 3.4+ replacement for the deprecated `log_stderror=yes` / `-E` flag.
- `mpath` is `/usr/lib/opensips/modules/` (not `/usr/lib/x86_64-linux-gnu/...`) — the from-source build installs to `PREFIX=/usr LIBDIR=lib`.

- [x] **Step 3: Write `e2e/opensips/entrypoint.sh` (stub form, TLS cert deferred)**

```sh
#!/bin/sh
set -e
exec opensips -F -m 128 -M 8
```

Then: `chmod +x e2e/opensips/entrypoint.sh`

- [x] **Step 3.5: Build the image (one-time, ~5-10 min from source)**

Run: `docker build -t sipmaid-dut-opensips:test e2e/opensips`
Expected: `Successfully tagged sipmaid-dut-opensips:test` (or buildkit equivalent). Builder stage compiles opensips 3.6 from source; runtime stage installs sipsak/tcpdump/ngrep and copies the install tree.

- [x] **Step 4: Run opensips standalone briefly to validate cfg syntax**

Run:
```bash
docker run --rm -d --name sipmaid-dut-opensips-probe \
  --network host \
  --user 0:0 \
  -v "$(pwd)/e2e/opensips/opensips.cfg:/etc/opensips/opensips.cfg:ro" \
  -v "$(pwd)/e2e/opensips/entrypoint.sh:/entrypoint.sh:ro" \
  --entrypoint /entrypoint.sh \
  sipmaid-dut-opensips:test
```
Expected: container ID printed. (`--user 0:0` is required because the Dockerfile's final `USER opensips` directive switches away from root; our entrypoint and cert dir need root for this dev DUT.)

- [x] **Step 5: Probe with sipsak from inside the container**

Run: `sleep 1 && docker exec sipmaid-dut-opensips-probe sipsak -s sip:healthcheck@127.0.0.1:5060`
Expected: exit status 0 and a 200 OK reply line in the output.

- [x] **Step 6: Stop probe container**

Run: `docker stop sipmaid-dut-opensips-probe`

- [x] **Step 7: Checkpoint**

`git status --short` shows `.gitignore` as the only tracked-file modification, plus untracked `docs/specs/` and `docs/plans/` entries (intentional — both files are written but not committed per user direction). No `e2e/` paths should appear — the `e2e/` line in `.gitignore` covers them. Move to Task 4.

---

## Task 4: compose.yaml with healthchecks

**Files:**
- Modify: `e2e/compose.yaml` (replace stub with real definition)

- [x] **Step 1: Replace `e2e/compose.yaml` contents**

```yaml
name: sipmaid-dut

services:
  rtpengine:
    image: ghcr.io/46labs/rtpengine:latest-14
    network_mode: host
    volumes:
      - ./rtpengine/rtpengine.conf:/etc/rtpengine/rtpengine.conf:ro
    # Explicit entrypoint: the 46labs image has /bin/bash as its ENTRYPOINT.
    # --log-stderr drives logs to docker (image's default syslog target is
    # /dev/log, which doesn't exist in the container without an explicit mount).
    entrypoint: ["/usr/bin/rtpengine"]
    command: ["--log-stderr", "--config-file=/etc/rtpengine/rtpengine.conf"]
    healthcheck:
      test: ["CMD-SHELL", "ss -lnu | grep -q ':2223 '"]
      interval: 2s
      timeout: 1s
      retries: 10
    restart: unless-stopped

  opensips:
    build: ./opensips
    network_mode: host
    user: "0:0"   # entrypoint writes certs to /etc/opensips/certs; Dockerfile sets USER opensips
    depends_on:
      rtpengine:
        condition: service_healthy
    volumes:
      - ./opensips/opensips.cfg:/etc/opensips/opensips.cfg:ro
      - ./opensips/entrypoint.sh:/entrypoint.sh:ro
      - opensips-certs:/etc/opensips/certs
    entrypoint: ["/entrypoint.sh"]
    healthcheck:
      test: ["CMD-SHELL", "sipsak -s sip:healthcheck@127.0.0.1:5060 >/dev/null 2>&1"]
      interval: 2s
      timeout: 1s
      retries: 15
    restart: unless-stopped

volumes:
  opensips-certs:
```

- [x] **Step 2: Bring the stack up**

Run: `docker compose -f e2e/compose.yaml up -d --wait`
Expected: both services report `healthy` and the command returns 0 within ~30 seconds.

- [x] **Step 3: Sanity-probe each service**

Run:
```bash
docker compose -f e2e/compose.yaml exec -T opensips \
  sipsak -s sip:healthcheck@127.0.0.1:5060
ss -lnu | grep -E ':5060|:2223|:3000[0-9]' | head -10
```
Expected: opensips returns 200 OK; `ss` shows listeners on `:5060` (opensips) and `:2223` (rtpengine).

- [x] **Step 4: Leave the stack running for the next task**

Do not `compose down`. Subsequent tasks iterate against this live stack.

- [x] **Step 5: Checkpoint**

`git status --short` shows `.gitignore` as the only tracked-file modification, plus untracked `docs/specs/` and `docs/plans/` entries (intentional — both files are written but not committed per user direction). No `e2e/` paths should appear — the `e2e/` line in `.gitignore` covers them. Move to Task 5.

---

## Task 5: dut-options.md — first sipmaid → DUT round trip

**Files:**
- Create: `e2e/tests/dut-options.md`

This is the first scenario. It exercises:
- sipmaid sending a SIP OPTIONS to a passthrough target
- opensips short-circuit replying 200
- UAS controlled endpoint receiving nothing (proves DUT didn't forward)

- [x] **Step 1: Build the sipmaid binary**

Run: `go build -o e2e/.sipmaid ./cmd/sipmaid`
Expected: `e2e/.sipmaid` exists and is executable.

- [x] **Step 2: Write `e2e/tests/dut-options.md`**

````markdown
```mermaid
sequenceDiagram
  %% @name dut-options
  %% @description OPTIONS to DUT itself — replied locally, never forwarded
  %% @tags dut, signaling
  %% @timeout 10s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp

  participant UAC
  participant DUT

  %% @timeout 5s
  UAC->>DUT: OPTIONS
  DUT-->>UAC: 200 OK
```
````

- [x] **Step 3: Validate the test parses**

Run: `./e2e/.sipmaid validate e2e/tests/dut-options.md`
Expected: exit 0, prints a parse-OK confirmation.

- [x] **Step 4: Run the scenario**

Run: `./e2e/.sipmaid run e2e/tests/dut-options.md`
Expected: PASS. Results markdown appears under `results/dut-options.md` (or wherever sipmaid writes results — check `cmd/sipmaid/run.go`).

- [x] **Step 5: If FAIL — debug, do not advance**

Common failures and probes:
- "connection refused" → DUT not up: `docker compose -f e2e/compose.yaml ps`
- "no response" → opensips OPTIONS branch not hit: `docker compose -f e2e/compose.yaml logs opensips | tail -30`
- sipsak healthcheck still passes but sipmaid fails → check sipmaid is sending with the expected R-URI; print captured packets via `tcpdump -i lo -n -A 'udp port 5060'`

- [x] **Step 6: Checkpoint**

`git status --short` shows `.gitignore` as the only tracked-file modification, plus untracked `docs/specs/` and `docs/plans/` entries (intentional — both files are written but not committed per user direction). No `e2e/` paths should appear — the `e2e/` line in `.gitignore` covers them. Move to Task 6.

---

## Task 6: Full INVITE routing path

**Files:**
- Modify: `e2e/opensips/opensips.cfg` (replace minimum cfg with full routing)

This is the biggest single config change. It introduces all modules and the full route block — but with no test added yet. The validation step is "opensips reloads clean and the existing OPTIONS test still passes."

- [x] **Step 1: Replace `e2e/opensips/opensips.cfg` contents in full**

```opensips
stderror_enabled=yes
log_level=3
udp_workers=2
auto_aliases=no

socket=udp:0.0.0.0:5060

mpath="/usr/lib/opensips/modules/"

loadmodule "proto_udp.so"
loadmodule "signaling.so"
loadmodule "sl.so"
loadmodule "tm.so"
loadmodule "rr.so"
loadmodule "dialog.so"
loadmodule "topology_hiding.so"
loadmodule "rtpengine.so"
loadmodule "sipmsgops.so"
loadmodule "maxfwd.so"
loadmodule "textops.so"

modparam("topology_hiding", "th_callid_passwd", "sipmaid_dut")
modparam("topology_hiding", "th_callid_prefix", "SIPMAID_")

modparam("rtpengine", "rtpengine_sock", "udp:127.0.0.1:2223")

route {
    if (!mf_process_maxfwd_header(10)) {
        sl_send_reply(483, "Too Many Hops");
        exit;
    }

    # OPTIONS short-circuit: any OPTIONS gets 200 OK from us directly.
    # In a closed-loop test DUT we never forward OPTIONS to a third party,
    # so an is_myself() guard isn't needed and avoids auto_aliases/0.0.0.0
    # reverse-resolution gotchas with host networking.
    if (is_method("OPTIONS")) {
        sl_send_reply(200, "OK");
        exit;
    }

    # Hidden-dialog sequential requests arrive with no Route headers and an
    # R-URI pointing at the DUT. topology_hiding_match() decodes the per-leg
    # Call-ID and restores dialog context.
    if (has_totag()) {
        if (topology_hiding_match()) {
            if (is_method("BYE"))    { rtpengine_delete(); }
            if (is_method("INVITE")) { rtpengine_offer();
                                       t_on_reply("MANAGE_REPLY");
                                       t_on_failure("MANAGE_FAILURE"); }
            route(RELAY);
            exit;
        }
        if (is_method("ACK")) {
            if (t_check_trans()) { t_relay(); }
            exit;
        }
        sl_send_reply(404, "Dialog Not Found");
        exit;
    }

    if (is_method("CANCEL")) {
        if (t_check_trans()) { t_relay(); }
        exit;
    }

    if (is_method("INVITE")) {
        # SBC dispatch: route by R-URI user (called number). Tests set
        # To-User to a phone-number identity; we look it up and rewrite
        # R-URI host/port to the destination endpoint. R-URI user-part
        # (the dialed number) is preserved end-to-end. Without this,
        # t_relay() forwards by the original R-URI host (the DUT itself)
        # and loops until Max-Forwards is exhausted.
        if ($rU =~ "^\+1") {
            $rd = "127.0.0.1";
            $rp = 15062;
        } else {
            sl_send_reply(404, "No Route");
            exit;
        }
        record_route();
        create_dialog();
        topology_hiding("UC");
        rtpengine_offer();
        t_on_reply("MANAGE_REPLY");
        t_on_failure("MANAGE_FAILURE");
        route(RELAY);
        exit;
    }

    sl_send_reply(405, "Method Not Allowed");
}

route[RELAY] {
    if (!t_relay()) { sl_reply_error(); }
}

onreply_route[MANAGE_REPLY] {
    if ($rs =~ "(18[0-3]|2[0-9][0-9])") {
        rtpengine_answer();
    }
}

failure_route[MANAGE_FAILURE] {
    rtpengine_delete();
}
```

- [x] **Step 2: Reload opensips by restarting the container**

Run: `docker compose -f e2e/compose.yaml restart opensips && docker compose -f e2e/compose.yaml ps`
Expected: opensips restarts and reaches `healthy` again within ~10s.

- [x] **Step 3: Re-run the OPTIONS scenario to confirm no regression**

Run: `./e2e/.sipmaid run e2e/tests/dut-options.md`
Expected: PASS (same as before).

- [x] **Step 4: Check opensips logs for module load issues**

Run: `docker compose -f e2e/compose.yaml logs opensips 2>&1 | grep -iE 'error|critical|cannot load' | head -20`
Expected: empty output. If anything appears, fix it before advancing — usually a missing module file path or a misspelled modparam.

- [x] **Step 5: Checkpoint**

`git status --short` shows `.gitignore` as the only tracked-file modification, plus untracked `docs/specs/` and `docs/plans/` entries (intentional — both files are written but not committed per user direction). No `e2e/` paths should appear — the `e2e/` line in `.gitignore` covers them. Move to Task 7.

---

## Task 7: dut-basic-udp.md — full call flow

**Files:**
- Create: `e2e/tests/dut-basic-udp.md`

- [x] **Step 1: Write `e2e/tests/dut-basic-udp.md`**

````markdown
```mermaid
sequenceDiagram
  %% @name dut-basic-udp
  %% @description Basic INVITE/200/ACK/BYE through DUT over UDP
  %% @tags dut, signaling
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
````

Phone-number identities are the SBC routing key. opensips dispatches by R-URI user-part (`$rU`) — any `+1NXXNXXXXXX` routes to UAS at `127.0.0.1:15062`. The `@header From-User`/`@header To-User` annotations override the participant-name default and put the numbers in From/To/R-URI.

The `DUT-->>UAC: 100 Trying` step is required — opensips auto-emits a provisional `100 Trying` response after each initial INVITE. Sipmaid's post-test message audit fails if any SIP message in an endpoint's log isn't accounted for by a step. Every subsequent INVITE-bearing test in this suite needs the 100 Trying line for the same reason.

- [x] **Step 2: Run the scenario**

Run: `./e2e/.sipmaid run e2e/tests/dut-basic-udp.md`
Expected: PASS. All 4 message pairs propagate, dialog cleanup audit shows no orphan messages.

- [x] **Step 3: If FAIL, the most likely cause is the BYE path**

If INVITE/200/ACK pass but BYE fails:
- BYE arrives at opensips with a `SIPMAID_*` Call-ID (per-leg hiding)
- `topology_hiding_match()` should decode it back; if it fails, the in-dialog branch falls through to the 404 reply
- Check `docker compose -f e2e/compose.yaml logs opensips 2>&1 | grep -iE 'topo|404|dialog' | tail -30`
- A common gotcha: `dialog` module needs `force_dialog` modparam on `topology_hiding` if the script's own `create_dialog()` isn't matched in time. If diagnosis points there, add `modparam("topology_hiding", "force_dialog", 1)` and restart opensips.

- [x] **Step 4: Checkpoint**

`git status --short` shows `.gitignore` as the only tracked-file modification, plus untracked `docs/specs/` and `docs/plans/` entries (intentional — both files are written but not committed per user direction). No `e2e/` paths should appear — the `e2e/` line in `.gitignore` covers them. Move to Task 8.

---

## Task 8: dut-topology-hiding.md — UC flag effects

**Files:**
- Create: `e2e/tests/dut-topology-hiding.md`

- [x] **Step 1: Write `e2e/tests/dut-topology-hiding.md`**

````markdown
```mermaid
sequenceDiagram
  %% @name dut-topology-hiding
  %% @description Verify DUT strips UAC topology before forwarding to UAS
  %% @tags dut, signaling, topology-hiding
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.header Via contains :5060
  %% @assert.header Contact contains did=
  %% @assert.header Call-ID matches SIPMAID_*
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
````

Assertions test the topology-hiding semantic (UAC's `:15060` port is gone, DUT port is present, dialog `did=` parameter and `SIPMAID_` Call-ID prefix appear) without binding to a specific advertised IP — opensips emits the bind address (`0.0.0.0`) verbatim in absence of `advertised_address`, and intentionally so for this loopback DUT.

**Coverage caveat:** these assertions are smoke-test-tier — they confirm that `topology_hiding("UC")` (the prod-matching combo) is engaged, not that every per-flag invariant holds. `Via contains :5060` proves the DUT port is present but doesn't *prove* UAC's Via was stripped (no negation operator; a leaked-alongside UAC Via would still satisfy the substring match). Empirical observation shows opensips emits a single DUT Via with UAC's Via absent. `Contact contains did=` proves the `did=` dialog parameter was injected; the empirical value `<sip:uac@.../;did=...>` also shows the original username preserved (which is what we want from prod).

Assertions attach to the preceding step (per `pkg/parser/parser.go:96` — post-message assertions attach to `lastStepIndex`) and evaluate against the receiver's `LastReceivedHeaders`. Placing them after `DUT->>UAS: INVITE` checks what UAS actually received.

Conventions inherited from Task 7: phone-number identities via `@header From-User`/`@header To-User` so opensips's inline R-URI dispatch (`if ($rU =~ "^\+1")`) matches; explicit `DUT-->>UAC: 100 Trying` step because opensips auto-emits the provisional and sipmaid's audit fails on any unaccounted SIP message.

- [x] **Step 2: Run the scenario**

Run: `./e2e/.sipmaid run e2e/tests/dut-topology-hiding.md`
Expected: PASS. All three header assertions on the downstream INVITE succeed.

- [x] **Step 3: If the Call-ID assertion fails**

Common cause: `topology_hiding("UC")` not rewriting Call-ID because dialog wasn't recognized. The `C` flag requires the topology_hiding module to manage the dialog. Verify by capturing the downstream INVITE:

```bash
sudo tcpdump -i lo -n -A 'udp port 15062' -c 4
# then re-run the test from another terminal
```
Look at the `Call-ID:` header — should start with `SIPMAID_`. If it doesn't, add `modparam("topology_hiding", "force_dialog", 1)` and restart opensips.

- [x] **Step 4: If the Via assertion fails**

Run a packet capture (same command), look at the `Via:` line of the INVITE the UAS receives. There should be exactly one `Via:` header containing the DUT port (`:5060`), not the UAC port (`:15060`). The host literal is whatever opensips binds to (`0.0.0.0` here, in absence of `advertised_address`) — assertions test the port and the `did=` Contact parameter, not a specific IP. If multiple Via headers leak through, the bare `topology_hiding()` call is the right escape; double-check the route is taking the initial-INVITE branch.

- [x] **Step 5: Checkpoint**

`git status --short` shows `.gitignore` as the only tracked-file modification, plus untracked `docs/specs/` and `docs/plans/` entries (intentional — both files are written but not committed per user direction). No `e2e/` paths should appear — the `e2e/` line in `.gitignore` covers them. Move to Task 9.

---

## Task 9: dut-reinvite-hold.md — sequential branch exercise

**Files:**
- Create: `e2e/tests/dut-reinvite-hold.md`

- [x] **Step 1: Write `e2e/tests/dut-reinvite-hold.md`**

````markdown
```mermaid
sequenceDiagram
  %% @name dut-reinvite-hold
  %% @description re-INVITE with a=sendonly traverses the DUT, rtpengine re-offers
  %% @tags dut, signaling, reinvite
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @sdp.direction sendonly
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.sdp.direction equals sendonly
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
````

Conventions inherited from Tasks 7-8: phone-number identities for R-URI dispatch, `DUT-->>UAC: 100 Trying` after each INVITE (initial and re-INVITE — opensips emits the provisional on both), and header/SDP assertions placed *after* the step whose received message we want to inspect (so they attach to the receiver's `LastReceivedHeaders`/`LastReceivedBody`).

Note: this assumes sipmaid supports a step-level `@sdp.direction` to set the SDP direction on the offered INVITE. Verify against the parser before running. If the annotation isn't supported, use `@header Content-Type: application/sdp` plus an explicit SDP body literal, or fall back to setting the direction via a per-participant default.

- [x] **Step 2: Verify sipmaid supports `@sdp.direction` as a setter**

Run: `grep -n 'sdp.direction\|sdpDirection' pkg/parser/parser.go pkg/types/types.go`
Expected: confirms the annotation is recognized. If not, drop the `%% @sdp.direction sendonly` line and arrange direction via the sipmaid mechanism that does exist (consult `cmd/sipmaid/run.go` or sipmaid's existing `media-call.md` example).

- [x] **Step 3: Run the scenario**

Run: `./e2e/.sipmaid run e2e/tests/dut-reinvite-hold.md`
Expected: PASS. The re-INVITE traverses the DUT and the UAS observes `a=sendonly`.

- [x] **Step 4: If the second INVITE fails with 404 from the DUT**

That means `topology_hiding_match()` returned false. Capture the re-INVITE that sipmaid sends:
```bash
sudo tcpdump -i lo -n -A 'udp port 5060' -c 2
# re-run the test
```
The Call-ID on the re-INVITE should match what UAC saw on the original outgoing INVITE. If sipmaid is generating a fresh Call-ID for the re-INVITE, that's a sipmaid bug — the dialog manager should reuse the original. Cross-reference with `pkg/dialog/`.

- [x] **Step 5: Checkpoint**

After committing Task 9's deliverables per `## Commit posture`, `git status --short` should be clean. Three commits land at this checkpoint: a `fix:` for `pkg/endpoint/diago.go` (re-INVITE in-dialog construction, line ~378), a `fix:` for `run.go` (surface `result.Error` after Console output, line ~309), and a `docs:` for `.gitignore` + `docs/specs/2026-05-17-e2e-dut-environment-design.md` + `docs/plans/2026-05-17-e2e-dut-environment.md`. No `e2e/` paths should appear — the `e2e/` rule in `.gitignore` covers them. Move to Task 10.

---

## Task 10: dut-cancel.md — failure_route validation

**Files:**
- Create: `e2e/tests/dut-cancel.md`

- [x] **Step 1: Write `e2e/tests/dut-cancel.md`**

````markdown
```mermaid
sequenceDiagram
  %% @name dut-cancel
  %% @description UAC cancels before UAS answers; DUT propagates CANCEL and tears rtpengine down
  %% @tags dut, signaling, cancel
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE

  UAC->>DUT: CANCEL
  DUT-->>UAC: 200 OK
  DUT->>UAS: CANCEL
  %% @assert.header CSeq contains CANCEL
  UAS-->>DUT: 200 OK
  UAS-->>DUT: 487 Request Terminated
  DUT-->>UAC: 487 Request Terminated
  UAC->>DUT: ACK
  DUT->>UAS: ACK
```
````

Conventions inherited from Tasks 7-8: phone-number identities and `DUT-->>UAC: 100 Trying` after the INVITE.

**Two CANCEL-specific conventions discovered during implementation (Round 10):**
1. **UAS auto-emits 100 Trying** ~200ms after receiving an INVITE — opensips waits for this provisional before forwarding CANCEL downstream (RFC 3261 §9.1 proxy semantics). So the mermaid MUST include a `UAS-->>DUT: 100 Trying` step between the inbound INVITE and the CANCEL flow.
2. **No `UAS-->>DUT: 200 OK` step for the CANCEL** — sipgo's transport layer auto-200s the CANCEL at the transaction level (before reaching sipmaid's test layer). The CANCEL flow goes: UAS receives CANCEL via tx.OnCancel hook → UAS sends 487 to the (still pending) INVITE → ACK arrives via tx.Acks() drainer.

- [x] **Step 2: Run the scenario**

Run: `./e2e/.sipmaid run e2e/tests/dut-cancel.md`
Expected: PASS. UAS observes CANCEL with CSeq method `CANCEL`; UAC observes 487; ACK on 487 completes.

- [x] **Step 3: Verify rtpengine cleared the session**

Immediately after the test, check rtpengine logs:

```bash
docker compose -f e2e/compose.yaml logs rtpengine 2>&1 | tail -40
```
Expected: log lines showing `delete` for the relevant call-id, and `0` active sessions reported on subsequent control calls. If `delete` doesn't appear, the `failure_route[MANAGE_FAILURE]` didn't fire — confirm the route ran via opensips logs (`grep -i 'failure\|MANAGE_FAILURE'`).

- [x] **Step 4: If failure_route never fires**

Likely cause: opensips didn't see the 487 as a "negative final reply" because `t_on_failure` was only set on the initial INVITE branch and the failure handler chained through differently. Add an `xlog("L_NOTICE", "MANAGE_FAILURE: status=$T_reply_code\n")` line at the top of the failure_route and re-run; the log will show whether the route is reached.

- [x] **Step 5: Checkpoint**

Task 10 closed during the Round 9-10 sipmaid fix cycle. The dut-cancel.md scenario passes end-to-end through opensips. Tracked sipmaid source changes from those rounds: `pkg/endpoint/diago.go` (CANCEL construction per RFC 3261 §9.1, OnCancel hook, tx.Acks drainer for non-2xx ACK observability, narrowed ErrTransactionCanceled swallow for the canonical 487-after-CANCEL case). Move to Task 11.

---

## Task 11: TLS — listener, cert entrypoint, dut-basic-tls.md

**Files:**
- Modify: `e2e/opensips/opensips.cfg` (add TLS socket + tls_mgm config)
- Modify: `e2e/opensips/entrypoint.sh` (add cert generation)
- Create: `e2e/tests/dut-basic-tls.md`

- [x] **Step 1: Replace `e2e/opensips/entrypoint.sh`**

```sh
#!/bin/sh
set -e
CERT_DIR=/etc/opensips/certs
if [ ! -f "$CERT_DIR/cert.pem" ]; then
    mkdir -p "$CERT_DIR"
    openssl req -x509 -newkey rsa:2048 -nodes -days 365 \
        -keyout "$CERT_DIR/key.pem" -out "$CERT_DIR/cert.pem" \
        -subj "/CN=sipmaid-dut" \
        -addext "subjectAltName=IP:127.0.0.1,DNS:sipmaid-dut" \
        2>/dev/null
    chmod 600 "$CERT_DIR/key.pem"
fi
exec opensips -F -m 128 -M 8
```

Then: `chmod +x e2e/opensips/entrypoint.sh`

- [x] **Step 2: Add TLS listener and tls_mgm config to `opensips.cfg`**

Insert after the existing `socket=udp:...` line:

```opensips
socket=tls:0.0.0.0:5061
```

Add `loadmodule` lines after the existing module block (after `loadmodule "textops.so"`):

```opensips
loadmodule "proto_tls.so"
loadmodule "tls_mgm.so"
loadmodule "tls_wolfssl.so"
```

Add modparam block before the `route {` block:

```opensips
modparam("tls_mgm", "tls_library", "wolfssl")
modparam("tls_mgm", "verify_cert",  "[default]", 0)
modparam("tls_mgm", "require_cert", "[default]", 0)
modparam("tls_mgm", "certificate",  "[default]", "/etc/opensips/certs/cert.pem")
modparam("tls_mgm", "private_key",  "[default]", "/etc/opensips/certs/key.pem")
modparam("tls_mgm", "method",       "[default]", "TLSv1.2+")
modparam("tls_mgm", "server_domain", "default=*:5061")
```

- [x] **Step 3: Restart opensips and verify cert generation**

Run:
```bash
docker compose -f e2e/compose.yaml restart opensips
docker compose -f e2e/compose.yaml exec -T opensips ls -la /etc/opensips/certs/
```
Expected: `cert.pem` and `key.pem` present, key has 600 permissions.

- [x] **Step 4: Verify TLS listener is up**

Run: `ss -lnt | grep ':5061 '`
Expected: TCP listener on port 5061 (TLS rides TCP).

- [x] **Step 5: Verify opensips healthcheck still green**

Run: `docker compose -f e2e/compose.yaml ps`
Expected: `opensips` status `healthy`.

- [x] **Step 6: Write `e2e/tests/dut-basic-tls.md`**

````markdown
```mermaid
sequenceDiagram
  %% @name dut-basic-tls
  %% @description Basic call through DUT over TLS, asserts handshake TLS version on the UAC→DUT leg
  %% @tags dut, signaling, tls
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  %% @assert.tls.version range >=1.2
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
````

Conventions inherited from Tasks 7-8: phone-number identities, `DUT-->>UAC: 100 Trying` step. The `@assert.tls.version` annotation attaches to the preceding step (per `pkg/parser/parser.go:96`) and evaluates against that step's transport context (`pkg/runner/runner.go:205-207`) — placing it right after `UAC->>DUT: INVITE` asserts on UAC's outbound TLS connection to DUT.

- [x] **Step 7: Run the scenario**

Run: `./e2e/.sipmaid run e2e/tests/dut-basic-tls.md`
Expected: PASS. TLS version asserted ≥ 1.2 on both legs.

- [x] **Step 8: If TLS handshake fails**

Inspect cert presence and validity:

```bash
docker compose -f e2e/compose.yaml exec -T opensips \
    openssl x509 -in /etc/opensips/certs/cert.pem -noout -text \
    | head -20
```

If sipmaid logs "tls: bad certificate" or similar, sipmaid is verifying the server cert and our self-signed isn't trusted. Check `pkg/endpoint/diago.go` for TLS client config — should be `InsecureSkipVerify: true` for the UAC side per the pattern from commit `c2e04c4`.

- [x] **Step 9: Checkpoint**

Task 11 closed. `dut-basic-tls.md` passes with TLS 1.3 negotiated on the UAC→DUT leg. opensips uses wolfSSL with separate `srv_default` and `cli_default` domains (set_domain_attr macro in modules/tls_mgm/tls_params.c searches server_domains first, so a shared "default" name silently skips client config — distinct names are required). R-URI dispatch is transport-aware via `$(socket_in(proto))`: TLS-in routes to UAS:15063/TLS, UDP-in routes to UAS:15062/UDP. Move to Task 12.

---

## Task 12: dut-media-anchored.md — RTP flows through rtpengine

**Files:**
- Create: `e2e/tests/dut-media-anchored.md`

- [x] **Step 1: Write `e2e/tests/dut-media-anchored.md`**

````markdown
```mermaid
sequenceDiagram
  %% @name dut-media-anchored
  %% @description Bidirectional RTP through rtpengine with audio cross-correlation
  %% @tags dut, media
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 3s
  %% @media.play audio/reference.wav
  %% @media.verify both
  %% @assert.media both bidirectional ssrc_stable rtcp_present
  Note over UAC,UAS: RTP Media

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
````

Conventions inherited from Tasks 7-8: phone-number identities, `DUT-->>UAC: 100 Trying` step. `@assert.media` is handled specially by the parser (buffered until a Note creates a media step — see `pkg/parser/parser.go:97-104`), so its position relative to the Note is fine.

**Media collector / observer gotcha (Round 12):** `@media.verify` MUST be set (e.g., `both` or `uas`) for the RTP observer to fire on incoming packets. Without verify, sipmaid only sets up a writer-side observer for the sender (`@media.play` side) but doesn't actively READ on the receiver side — and the observer only counts packets that flow through the read path. With no `verify`, the receiver shows `recv_pkts=0` even though the OS socket DOES receive the packets (confirmed via tcpdump).

**Bidirectional play gap (sipmaid v2 design limit):** `@media.play <file>` plays from `step.From` only. There is no current way to drive both sides to send simultaneously from a single media step. The assertion `bidirectional` requires both directions of RTP, which can't happen without a UAS-side play directive. Workaround for now: assert one-way (`@assert.media UAS ssrc_stable`) rather than bidirectional. Documented as future sipmaid v2 enhancement.

- [x] **Step 2: Run the scenario**

Run: `./e2e/.sipmaid run e2e/tests/dut-media-anchored.md`
Expected: PASS. UAS receives 100+ packets through rtpengine with stable SSRC; cross-correlated audio score ≥ 0.9 between play and recording.

- [x] **Step 3: If media doesn't flow**

Two most likely causes:

a) **SDP not rewritten by rtpengine** — capture the INVITE arriving at UAS and inspect the SDP `c=` line and the `m=audio` port. The IP should be `127.0.0.1` and the port should be in the 30000-30099 range, not the UAC's `15060`. If it shows UAC's address, `rtpengine_offer()` isn't running on the initial INVITE; double-check the route order.

b) **rtpengine SSRC rewrite not engaging** — check rtpengine logs for the offer/answer cycle:
```bash
docker compose -f e2e/compose.yaml logs rtpengine 2>&1 | grep -iE 'offer|answer' | tail -20
```

- [x] **Step 4: Checkpoint**

Task 12 closed. UAS receives 100 RTP packets through rtpengine, SSRC stable, audio cross-correlation perfect (score 1.00 against the played reference.wav). Bidirectional assertion deferred — see "Bidirectional play gap" note above. Move to Task 13.

---

## Task 13: dut-srtp-passthrough.md — SDES survives traversal

**Files:**
- Create: `e2e/tests/dut-srtp-passthrough.md`

- [x] **Step 1: Write `e2e/tests/dut-srtp-passthrough.md`**

````markdown
```mermaid
sequenceDiagram
  %% @name dut-srtp-passthrough
  %% @description SDES SRTP offered by both sides, rtpengine anchors media
  %% @tags dut, media, srtp
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls srtp=sdes
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls srtp=sdes
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.sdp.crypto contains AES_CM_128_HMAC_SHA1_80
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 3s
  %% @assert.media both bidirectional
  Note over UAC,UAS: SRTP Media

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
````

Conventions inherited from Tasks 7-8: phone-number identities, `DUT-->>UAC: 100 Trying` step. `@assert.sdp.crypto` is placed *after* `DUT->>UAS: INVITE` so it evaluates against UAS's received SDP (the rewritten downstream offer post-rtpengine SDES handling). `@assert.media` follows the Note (parser buffers it onto the media step).

Verified participant-key syntax against `pkg/parser/parser.go:496` (`case "srtp":`) and the in-source example at `pkg/parser/parser.go:794` (`UAC srtp=sdes crypto=AES_CM_128_HMAC_SHA1_80`) — bare `srtp=sdes`, no `media.` prefix. Optional `srtp_crypto=...` for cipher pin.

- [x] **Step 2: Verify sipmaid SRTP participant syntax**

Run: `grep -n 'srtp\|sdes\|crypto' pkg/parser/parser.go pkg/types/types.go pkg/endpoint/*.go | head -20`
Look for how SRTP is enabled per participant. If the key is e.g. `crypto=sdes` or set via `transport=tls,sdes`, adjust the scenario file accordingly.

- [x] **Step 3: Run the scenario**

Run: `./e2e/.sipmaid run e2e/tests/dut-srtp-passthrough.md`
Expected: PASS. Crypto attribute reaches UAS, UAS receives the SRTP stream with stable SSRC and `srtp=sdes` reported by the media collector. Bidirectional defer per Task 12's note.

- [x] **Step 4: If crypto doesn't appear in the downstream SDP**

rtpengine by default rewrites the `m=audio` line but should preserve crypto attributes for SDES passthrough. Inspect the SDP arriving at UAS — if the `a=crypto` line is missing, rtpengine is being asked to terminate rather than relay. Default `rtpengine_offer()` without flags should be relay mode; if not, pass `transport-protocol=RTP/SAVP` or similar to keep both sides on SRTP. Consult the opensips rtpengine module docs and adjust the `rtpengine_offer()` call.

- [x] **Step 5: Checkpoint**

`git status --short` shows `.gitignore` as the only tracked-file modification, plus untracked `docs/specs/` and `docs/plans/` entries (intentional — both files are written but not committed per user direction). No `e2e/` paths should appear — the `e2e/` line in `.gitignore` covers them. Move to Task 14.

---

## Task 14: Full suite + justfile UX polish

**Files:**
- Modify: `e2e/justfile` (replace stub with the full recipe)

- [ ] **Step 1: Replace `e2e/justfile` contents**

```just
# sipmaid e2e DUT recipes — gitignored, local-only.
# Run from the repo root: `just -f e2e/justfile test`

set shell := ["bash", "-cu"]

# Default: list recipes
default:
    @just -f e2e/justfile --list

# Run e2e scenarios. With no arg, runs the full suite under e2e/tests/.
# With an arg, treats it as a path or glob under e2e/tests/.
test pattern='':
    @docker compose -f e2e/compose.yaml ps --status running --quiet \
        | grep -q . || docker compose -f e2e/compose.yaml up -d --wait
    @docker compose -f e2e/compose.yaml exec -T opensips \
        sipsak -s sip:healthcheck@127.0.0.1:5060 >/dev/null \
        || (echo "DUT not responding" && exit 1)
    go build -o e2e/.sipmaid ./cmd/sipmaid
    @if [ -z "{{pattern}}" ]; then \
        ./e2e/.sipmaid run e2e/tests/; \
    else \
        ./e2e/.sipmaid run e2e/tests/{{pattern}}; \
    fi

# Tear the DUT down explicitly (named volumes too)
down:
    docker compose -f e2e/compose.yaml down -v

# Tail logs from both services
logs:
    docker compose -f e2e/compose.yaml logs -f

# Force-rebuild opensips image (cert iteration, sipsak change, etc.)
rebuild:
    docker compose -f e2e/compose.yaml build --no-cache opensips
    docker compose -f e2e/compose.yaml up -d --wait
```

- [ ] **Step 2: Run the full suite via just**

Run: `just -f e2e/justfile test`
Expected: all 8 scenarios PASS. Report lines for each test print to stdout; results markdown files appear under sipmaid's results output directory.

- [ ] **Step 3: Run a single test by name via just**

Run: `just -f e2e/justfile test dut-cancel.md`
Expected: only `dut-cancel.md` runs, PASSes.

- [ ] **Step 4: Run by glob**

Run: `just -f e2e/justfile test 'dut-basic-*'`
Expected: both `dut-basic-udp.md` and `dut-basic-tls.md` run.

- [ ] **Step 5: Tear down to confirm clean shutdown**

Run: `just -f e2e/justfile down && docker compose -f e2e/compose.yaml ps`
Expected: no `sipmaid-dut` services listed.

- [ ] **Step 6: Final state check**

Run: `git status --short`
Expected: a single modified file (`.gitignore`) and an untracked `docs/specs/2026-05-17-e2e-dut-environment-design.md` and `docs/plans/2026-05-17-e2e-dut-environment.md`. The entire `e2e/` tree should be silently ignored — not listed.

- [ ] **Step 7: Done — do not commit**

Stop here per user instruction. The DUT is operational, the scenarios pass, and nothing is staged. If the user later wants to keep any of this, they'll direct it as a separate, scoped commit.

---

## Self-review against the spec

| Spec section | Plan task(s) |
|---|---|
| Topology (host net, 127.0.0.1, port plan) | 1, 2, 3, 4 |
| File layout | 1, 2, 3, 4, 11, 14 |
| opensips Dockerfile + sipsak | 3 |
| opensips.cfg routing (initial + sequential + CANCEL + failure_route) | 3 (min), 6 (full) |
| TLS listener + cert entrypoint | 11 |
| rtpengine.conf | 2 |
| compose.yaml + healthchecks | 4 |
| justfile | 1 (stub), 14 (full) |
| Scenario: dut-options | 5 |
| Scenario: dut-basic-udp | 7 |
| Scenario: dut-topology-hiding | 8 |
| Scenario: dut-reinvite-hold | 9 |
| Scenario: dut-cancel | 10 |
| Scenario: dut-basic-tls | 11 |
| Scenario: dut-media-anchored | 12 |
| Scenario: dut-srtp-passthrough | 13 |
| Coverage matrix (v2 features ↔ tests) | implicit in 5–13 |
| Pitfalls 1–7 | called out inline in each relevant task's failure-mode guidance |
| Gitignore policy | 1, plus checkpoint at end of every task |
| Commit posture | enforced by "checkpoint" steps that read `git status --short` instead of running `git commit` |

No gaps. No placeholder steps. No "TBD" or "etc." Type and identifier consistency verified — `MANAGE_REPLY`, `MANAGE_FAILURE`, `RELAY` route names are used identically in all three places they appear (Task 3 stub doesn't introduce them; Task 6 introduces all three and they're stable from there).

Two annotation assumptions in Tasks 9 and 13 are flagged with explicit verification steps because they touch sipmaid features I haven't read end-to-end yet — `@sdp.direction` as a setter, and the SRTP participant key. Those steps will adjust the scenario file if my assumption is wrong rather than push forward with broken syntax.

---

## Execution

Plan complete and saved to `docs/plans/2026-05-17-e2e-dut-environment.md`.

Two execution options:

1. **Subagent-driven (recommended)** — dispatch one fresh subagent per task, review the diff between each, fast iteration with clean context per task.
2. **Inline execution** — execute tasks in this session using `superpowers:executing-plans`, batch through with checkpoints.

Which approach?
