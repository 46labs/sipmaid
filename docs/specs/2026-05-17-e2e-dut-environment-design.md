# E2E DUT environment — design

Date: 2026-05-17
Status: design approved; `e2e/` tree stays gitignored (throw-away); the spec and plan are committed as design records; Task 9 cycle landed two real sipmaid v2 source fixes (`pkg/endpoint/diago.go` re-INVITE construction, `run.go` audit-error surfacing).

## Purpose

Validate sipmaid v2 (signaling, TLS, media collectors, assertions, SRTP) end-to-end against a real SIP/RTP intermediary. Replace the synthetic `127.0.0.1:15070` target in `tests/three-party-dut.md` with an actual opensips + rtpengine stack so the v2 surface is exercised against production-shaped behavior — record-route, topology hiding, media anchoring, TLS termination, SDES — without inventing scenarios sipmaid doesn't already cover.

Throw-away environment by intent: lives entirely under `e2e/` in the repo, gitignored, never pushed.

## Scope

In scope:
- Stateful proxy DUT (opensips) with rtpengine media anchor
- Transports: UDP and TLS
- Media: plain RTP, SDES-SRTP (passthrough)
- Topology hiding: `topology_hiding("UC")` with `SIPMAID_` Call-ID prefix
- 8 scenarios as Mermaid `.md` tests under `e2e/tests/`
- One-recipe `justfile` driving the whole loop

Out of scope (call-flow features the DUT cannot do without b2b_logic, intentionally deferred):
- REFER / blind transfer / attended transfer
- Forked offers (multiple UAS branches)
- Codec transcoding
- Authentication (`auth_db`, digest challenges)
- Benchmark mode against the DUT (separate spec when needed)
- Replay/CDR/accounting

## Topology

```
host (Linux, 127.0.0.1 for everything)
┌──────────────────────────────────────────────────────────────────────┐
│ sipmaid (host process, run from justfile)                            │
│   UAC: 127.0.0.1:15060/udp, :15061/tls                               │
│   UAS: 127.0.0.1:15062/udp, :15063/tls                               │
└─────────┬────────────────────────────────────┬───────────────────────┘
          │                                    │
          ▼                                    ▼
┌──────────────────────────────┐   ┌────────────────────────────────┐
│ opensips (host net container)│   │ rtpengine (host net container) │
│   :5060/udp  :5061/tls       │   │   ng control 127.0.0.1:2223    │
│   topology_hiding, rtpengine │◄──┤   media 30000-30099/udp        │
│   tls_wolfssl                │   │   interface=127.0.0.1          │
└──────────────────────────────┘   └────────────────────────────────┘
```

Single-host. Host networking. Everything binds on `0.0.0.0`; in absence of `advertised_address`, opensips emits the bind literal in Via/Contact. Tests target `127.0.0.1` and assert on topology-hiding *semantics* (DUT port present, UAC port absent, `did=` Contact parameter, `SIPMAID_` Call-ID prefix) rather than a specific advertised IP — advertising loopback would be meaningless to off-host devices anyway. Sipmaid loopback test ports (15060–15099) stay disjoint from DUT ports (5060/5061, 2223, 30000–30099) so `go test ./...` parallel safety holds.

## File layout

```
sipmaid/
├── .gitignore                          # one-line change: add 'e2e/'
└── e2e/                                # entire tree gitignored
    ├── justfile                        # one recipe: test [pattern]
    ├── compose.yaml                    # opensips + rtpengine, host net
    ├── opensips/
    │   ├── Dockerfile                  # multi-stage from-source build, sipsak in runtime layer
    │   ├── opensips.cfg                # stateful proxy + topology_hiding + rtpengine
    │   └── entrypoint.sh               # Task 3: stub; Task 11: generates self-signed RSA cert on first boot
    ├── rtpengine/
    │   └── rtpengine.conf              # interface=127.0.0.1, 30000-30099, ng :2223
    └── tests/
        ├── dut-basic-udp.md
        ├── dut-basic-tls.md
        ├── dut-topology-hiding.md
        ├── dut-media-anchored.md
        ├── dut-srtp-passthrough.md
        ├── dut-reinvite-hold.md
        ├── dut-cancel.md
        └── dut-options.md
```

The `e2e/` tree stays gitignored and untracked — it's throw-away validation infrastructure that doesn't ship. This spec and the implementation plan under `docs/plans/` ARE committed as design records (per the user's documentation rule: "Specs are living decision records, not throwaway artifacts"). Sipmaid v2 source fixes discovered while exercising the DUT (e.g. Task 9's `pkg/endpoint/diago.go` re-INVITE fix and `run.go` audit-error surfacing) are committed as standalone `fix:` commits, not bundled with the e2e work. `AGENTS.md:125` still names the legacy `docs/superpowers/specs/` path from earlier superpowers-driven work; refreshing it is out of scope for this spec.

## Components

### opensips

Built from source via the multi-arch Dockerfile copied from `~/.local/dev/pee` branch `feat/multiarch:opensips/Dockerfile` (~64 lines, two-stage: `debian:bookworm-slim` builder + slim runtime). Compiles opensips 3.6 with the default module set plus the opt-in modules we need (`tls_wolfssl`, `tls_mgm`, `proto_tls`); runtime layer installs `sipsak`, `tcpdump`, `ngrep` for SIP-layer healthchecking and on-host debugging.

Why from-source rather than the apt-packaged `opensips/opensips:3.6` image: the Debian package upstream ships without `proto_udp.so` or `proto_tcp.so` as loadable modules, which would lose UDP for the bulk of our scenarios. Building from source picks up both via the static-modules path in `sr_module.c`.

```bash
# one-time copy at Task 3
git -C ~/.local/dev/pee show origin/feat/multiarch:opensips/Dockerfile \
    > e2e/opensips/Dockerfile
```

The resulting image is local-only (tagged `sipmaid-dut-opensips:test` during standalone probing, then rebuilt automatically by `docker compose build`). Build time ~2 minutes; subsequent rebuilds are cache-hot.

Config (`opensips.cfg`) is ~120 lines, no database, R-URI-driven routing. **The block below is the final target state (post-Task 11).** Through Task 7 the file is UDP-only; the `socket=tls:...` line, the three TLS module loads, and the `tls_mgm` modparams are added by Task 11.

```opensips
log_level=3
stderror_enabled=yes
udp_workers=2
auto_aliases=no

socket=udp:0.0.0.0:5060
socket=tls:0.0.0.0:5061

mpath="/usr/lib/opensips/modules/"

loadmodule "proto_udp.so"
loadmodule "proto_tls.so"
loadmodule "tls_mgm.so"
loadmodule "tls_wolfssl.so"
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

modparam("tls_mgm", "tls_library", "wolfssl")
modparam("tls_mgm", "verify_cert", "[default]", 0)
modparam("tls_mgm", "require_cert", "[default]", 0)
modparam("tls_mgm", "certificate",  "[default]", "/etc/opensips/certs/cert.pem")
modparam("tls_mgm", "private_key",  "[default]", "/etc/opensips/certs/key.pem")
modparam("tls_mgm", "method",       "[default]", "TLSv1.2+")
modparam("tls_mgm", "server_domain", "default=*:5061")

modparam("topology_hiding", "th_callid_passwd", "sipmaid_dut")
modparam("topology_hiding", "th_callid_prefix", "SIPMAID_")

modparam("rtpengine", "rtpengine_sock", "udp:127.0.0.1:2223")

route {
    if (!mf_process_maxfwd_header(10)) {
        sl_send_reply(483, "Too Many Hops");
        exit;
    }

    if (is_method("OPTIONS")) {
        sl_send_reply(200, "OK");
        exit;
    }

    # Hidden-dialog sequential requests arrive with no Route headers and an
    # R-URI pointing at the DUT. topology_hiding_match() decodes the per-leg
    # Call-ID and restores dialog context so the request can be relayed back
    # to the correct peer. Required for BYE, re-INVITE, and in-dialog ACKs
    # when C flag is in play.
    # (opensips topology_hiding README, Example 1.12)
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
        record_route();
        create_dialog();
        topology_hiding("UC");
        rtpengine_offer();
        t_on_reply("MANAGE_REPLY");
        t_on_failure("MANAGE_FAILURE");   # tear rtpengine down on 4xx/5xx/6xx and CANCEL→487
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
    # Reached on negative final replies (incl. 487 from a CANCELed INVITE)
    # and on transaction timeout. rtpengine_delete() is idempotent on
    # already-cleaned sessions, so calling it here is safe.
    rtpengine_delete();
}
```

`topology_hiding("UC")` matches the production opensips usage in PEE. Do not change the flag combo here — the DUT exists to validate prod-shape behavior, so the cfg call must stay `topology_hiding("UC")`. Together with the `th_callid_prefix="SIPMAID_"` and `th_callid_passwd="sipmaid_dut"` modparams, the observable effects on the downstream INVITE that UAS receives are:

- Via: only the DUT's Via remains (UAC's Via stripped/restored on the in-dialog path).
- Contact: rewritten with the DUT host (bind literal `0.0.0.0` here, absent `advertised_address`), a `did=...` URI parameter for dialog tracking, and the original username preserved.
- Call-ID: rewritten to `SIPMAID_<encoded>`, decoded back via `topology_hiding_match()` on sequential requests.

These are the targets `dut-topology-hiding.md` asserts on. Cert/key material for TLS lives in a named Docker volume (`opensips-certs`) populated by the entrypoint on first boot, not in a checked-in `e2e/certs/` directory.

Entrypoint (`entrypoint.sh`) — **final state after Task 11**. Task 3 lands a stub form (`#!/bin/sh` + `exec opensips -F -m 128 -M 8`); Task 11 replaces it with the cert-generating variant below, which writes a self-signed cert on first boot if one isn't present in the persisted volume:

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
fi
exec opensips -F -m 128 -M 8
```

RSA, not EC — matches the wolfSSL compat fix from commit `c2e04c4`. No `-E` flag — opensips 3.4+ replaces it with `stderror_enabled=yes` in the cfg (already set).

### rtpengine

Image: `ghcr.io/46labs/rtpengine:latest-14` — same image peeredge platform operator uses (`~/.local/dev/peeredge/platform/operator/internal/config/defaults.go:377`). `latest-14` pins the major version (mr14.x), so patch/minor updates roll in without API breaks.

Config (`rtpengine.conf`):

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
```

100-port window for media. NG control on loopback only — opensips and rtpengine share host net. `delete-delay=0` so call state vanishes the instant BYE clears (clean test isolation). Recording infrastructure present but inert — flip on via NG `start-recording` per-test if pcaps are needed.

The 46labs rtpengine image's default ENTRYPOINT is `/bin/bash`, and the INI `log-stderr` option is inert in this build, so compose pins both explicitly: `entrypoint: ["/usr/bin/rtpengine"]` plus `command: ["--log-stderr", "--config-file=/etc/rtpengine/rtpengine.conf"]`.

### compose.yaml

```yaml
name: sipmaid-dut

services:
  rtpengine:
    image: ghcr.io/46labs/rtpengine:latest-14
    network_mode: host
    volumes:
      - ./rtpengine/rtpengine.conf:/etc/rtpengine/rtpengine.conf:ro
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

opensips healthcheck uses sipsak — sends a SIP OPTIONS, expects any response. Validates SIP parser, routing, and transport in one shot. The opensips.cfg `OPTIONS` short-circuit replies `200 OK` so this lands cleanly.

### justfile

One recipe, optional glob pattern. **The recipe below is the Task 14 target state.** Through Task 13 the `e2e/justfile` contains only `default` and `down` recipes; the `test` recipe lands at Task 14.

```just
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
```

- `just test` — full suite
- `just test dut-basic-udp.md` — single
- `just test 'dut-srtp*.md'` — glob

DUT stays running between invocations for fast iteration. Teardown is plain `docker compose -f e2e/compose.yaml down` — no recipe wrapper for a one-liner.

## Scenario matrix

| File | Transport | Sipmaid features | Pass criteria |
|---|---|---|---|
| `dut-basic-udp.md` | UDP/UDP | signaling forwarding, dialog, BYE | 200 on INVITE+BYE; cleanup audit clean |
| `dut-basic-tls.md` | TLS/TLS | TLS handshake both legs, `@assert.tls.version`, `@assert.tls.cipher` | handshake + cipher asserted |
| `dut-topology-hiding.md` | UDP | `@assert.header` Via host, Contact host, Call-ID prefix (glob match) | UAS sees DUT in Via, DUT in Contact, Call-ID rewritten to `SIPMAID_*` |
| `dut-media-anchored.md` | UDP+RTP | `@media sendrecv`, `@assert.media both bidirectional ssrc_stable rtcp_present`, audio cross-correlation | rtpengine SSRC at UAS, reference audio survives round-trip |
| `dut-srtp-passthrough.md` | TLS+SDES | `@assert.sdp.crypto`, `@assert.media both bidirectional` | crypto offered, RTP anchored, both sides decode |
| `dut-reinvite-hold.md` | UDP | sequential INVITE `a=sendonly`, `@assert.sdp.direction equals sendonly` | re-INVITE forwarded, rtpengine offer re-run, direction propagated |
| `dut-cancel.md` | UDP | UAC CANCEL pre-200, `@assert.header CSeq contains CANCEL` | UAS sees CANCEL, UAC sees 487, no leaked dialog |
| `dut-options.md` | UDP | OPTIONS to DUT itself | 200 from DUT, never forwarded to UAS |

Each test follows the sipmaid passthrough model: UAC and UAS are controlled (`bind=...`), DUT is `type=passthrough target=127.0.0.1:5060` (or 5061 for TLS). Arrows landing on the DUT cause sipmaid to send to the DUT socket; arrows from the DUT cause sipmaid to expect the message at the destination's controlled peer. Annotations on `DUT->>UAS:` lines assert on what the UAS actually receives.

Example — `dut-topology-hiding.md`:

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

  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  %% @assert.header Via contains 127.0.0.1:5060
  %% @assert.header Contact contains 127.0.0.1:5060
  %% @assert.header Call-ID matches SIPMAID_*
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

Two conventions every INVITE-based scenario in this suite follows:
- **Phone-number identities** (`@header From-User`/`@header To-User` with `+1...` numbers) — drives the opensips dispatch from R-URI user.
- **Explicit `DUT-->>UAC: 100 Trying` step** — opensips auto-emits a provisional `100 Trying` after every initial INVITE; sipmaid's post-test audit fails on any unaccounted-for SIP message, so the step must be declared.

## Coverage versus sipmaid v2 surface

| v2 capability | Covered by |
|---|---|
| Signaling forwarding | 1 |
| TLS handshake + assertions | 2 |
| Header assertions | 3, 6, 7 |
| Topology hiding | 3 |
| Dialog tracking + sequential | 6 |
| CANCEL transaction | 7 |
| Media anchor + RTP collectors | 4 |
| SDP assertions | 5, 6 |
| Bidirectional / SSRC / RTCP checks | 4, 5 |
| Audio play + verify + cross-correlation | 4 |
| SRTP / SDES | 5 |
| Setup/teardown hooks | not exercised — no DUT provisioning needed for static config |
| Benchmark runner | deferred — separate spec when needed |

## Pitfalls flagged for implementation

These need verification during the build step, not at design time:

1. **Default Via rewriting under `topology_hiding()` in opensips 3.6.4.** Default behavior is to strip and restore Via/Record-Route/Route headers; downstream should see only the DUT's Via. Verify with the first `dut-topology-hiding.md` run that no UAC Via leaks to UAS.

2. **`th_callid_prefix` activation requires `C` flag.** Prefix only takes effect when `topology_hiding("...C...")` is called (which we do). peeredge uses both `passwd` and `prefix` (`~/.local/dev/peeredge/switch/switch/opensips/peeredge.j2:1044-1045`); replicating that pattern should be sufficient. Verify the downstream Call-ID actually matches `SIPMAID_*` on first run.

3. **`failure_route[MANAGE_FAILURE]` firing on CANCEL→487.** opensips runs the failure route on negative final replies including `487 Request Terminated`. Confirm rtpengine logs show the delete during the `dut-cancel.md` scenario, not just on `BYE`-driven teardowns.

4. **`opensips-cli` availability in the base image.** Healthcheck uses sipsak, so this is not required, but documentation may still reference `opensips-cli` for runtime probes. If absent and needed, add it to the local Dockerfile alongside sipsak.

5. **rtpengine NG ping for a tighter healthcheck.** Port-listen check is good enough for `up --wait`, but a real NG `ping` would catch a hung rtpengine. Implementation can upgrade to a bencode `ping` payload via `nc` if motivated.

6. **TLS cert SAN.** Cert SAN is hardcoded `IP:127.0.0.1,DNS:sipmaid-dut`. Sipmaid v2 TLS client side currently skips verification (commit `c2e04c4` introduced self-signed for UAS); we expect the same on the UAC side. If sipmaid's TLS client tightens verification later, the cert script needs to be made parameterizable.

7. **OPTIONS short-circuit fires for any OPTIONS.** The route replies `200 OK` to any OPTIONS without an `is_myself()` guard, because `auto_aliases` does not resolve with `socket=udp:0.0.0.0:5060`. Safe for this closed-loop DUT — OPTIONS is never forwarded to a third party.

## Decisions

| Decision | Choice | Why |
|---|---|---|
| DUT role | Stateful proxy + rtpengine anchor | Simplest config that exercises every sipmaid v2 feature except b2b-only ones |
| Transports | UDP + TLS | Covers v2 TLS assertion code path; TCP unused by current sipmaid tests |
| Media security | SDES-SRTP passthrough | Covers v2 SDES code path without rtpengine SDES termination complexity |
| Topology hiding | `topology_hiding("UC")` proxy module, not b2b_logic | Single Call-ID prefix, dialog-aware, lightweight; b2b adds postgres + b2b_entities |
| Call-ID prefix | `SIPMAID_` | Easy assertion target on UAS side, makes DUT-rewritten Call-IDs obvious in logs |
| Location | `e2e/` inside sipmaid repo, gitignored | Single-recipe just integration; whole tree excluded from version control per user direction |
| Commit posture | Nothing committed, including this spec | User explicitly directed no work from this experiment lands in git |
| Task runner | justfile | Matches existing tooling (`~/.local/dev/pee` uses just) |
| Network | Host networking, all loopback (127.0.0.1) | Portable across dev workstations; no `HOST_IP` env, no SDP rewrite |
| TLS certs | Self-signed RSA, generated in opensips entrypoint, persisted in named volume | RSA for wolfSSL compat (commit `c2e04c4`); regenerate by deleting the volume |
| Image pinning | opensips built locally from source via `~/.local/dev/pee:feat/multiarch/opensips/Dockerfile` (clones opensips `3.6` branch HEAD); rtpengine `ghcr.io/46labs/rtpengine:latest-14` (mutable major-channel tag — moves within mr14.x) | From-source opensips because the apt-packaged image drops `proto_udp.so`. rtpengine on `latest-14` follows peeredge platform's own pin (`~/.local/dev/peeredge/platform/operator/internal/config/defaults.go:377`). Not a digest-level pin |
| Healthchecks | sipsak SIP OPTIONS for opensips, port-listen for rtpengine | Same pattern as `~/.local/dev/pee/opensips/Dockerfile` |
| Scenario count | 8 `.md` tests | Covers every non-b2b feature in v2 with minimum surface |
| REFER / transfer / fork | Out of scope | Needs b2b_logic; intentionally deferred |

## References

- `~/.local/dev/peeredge/switch/switch/docker/Dockerfile` — image base + module set reference
- `~/.local/dev/peeredge/switch/switch/opensips/peeredge.j2:1042-1045` — topology_hiding param usage in production
- `~/.local/dev/peeredge/switch/switch/opensips/peeredge_media.j2` — rtpengine offer/answer/delete route reference
- `~/.local/dev/pee/opensips/Dockerfile` — sipsak as healthcheck precedent
- `~/.local/dev/peeredge/platform/operator/internal/config/defaults.go:377` — rtpengine image tag precedent
- `~/.local/dev/rtpengine/docker/rtpengine.conf` — config skeleton starting point
- sipmaid `tests/three-party-dut.md` — passthrough model the e2e tests follow
- sipmaid `AGENTS.md` — passthrough detection rule, port range disjointness
