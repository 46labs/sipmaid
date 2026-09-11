# Advertised Address Split

Separate the address sipmaid binds from the address it advertises, so an
endpoint behind 1:1 NAT puts its reachable address in SIP and SDP.

## Goal

Two new participant attributes:

```
%% @participant.UAC bind=10.0.1.7:15060 advertise_sip=52.1.2.3 advertise_media=52.1.2.3
```

- `advertise_sip=host[:port]` drives request Via/Contact/From, 2xx Contact,
  reliable-18x Contact, the sipgo client hostname and port, the user-agent
  hostname, and the TLS self-signed cert SAN.
- `advertise_media=ip` drives the SDP `c=` and `o=` lines.
- `bind=` keeps its meaning: the address the socket binds.

Both default to the bind host (and, for `advertise_sip`, the bind port), so
every existing scenario is byte-identical on the wire.

## Constraints

- An EC2 Elastic IP is 1:1 NAT. The instance never holds the public address:
  binding it fails, binding the private address advertises `10.x` to the SBC.
- PEE performs no NAT traversal, so a wrong Contact is not repaired downstream.
- The same split exists in PEE's OpenSIPS (`AdvertiseIp` vs pod IP) and in
  FreeSWITCH (`ext-sip-ip` / `ext-rtp-ip`).

## Design

### Resolution

Both attributes are parsed by `types.SplitAdvertiseSIP` and
`types.ParseAdvertiseMedia`, shared by the parser-time validator and the
endpoint so the two cannot drift on what they accept. Both reject a value that
still contains a `{var}` placeholder: `Variables.Resolve` leaves an unknown key
untouched, and a missing setup variable must fail the start rather than put
braces in a Via header. `advertise_media` accepts either family.

`Diago.Start` splits `cfg.Bind` once, then resolves three fields on the
endpoint:

| Field | Source | Fallback |
|---|---|---|
| `advHost` | `advertise_sip` host part | bind host |
| `advPort` | `advertise_sip` port part | bind port |
| `advMediaIP` | `advertise_media` | bind host |

Every site that today re-splits `d.cfg.Bind` for an advertised value reads
these fields instead. `net.SplitHostPort(d.cfg.Bind)` survives only where the
real socket address is meant.

### Signaling

Sites in `pkg/endpoint/diago.go` that switch to `advHost` / `advPort`:

- `sipgo.WithUserAgentHostname` (741)
- `generateSelfSignedCert` SAN (773)
- `sipgo.WithClientHostname` + `WithClientPort` (1374)
- request From, Contact, Via (1410 and its consumers)
- 2xx Contact (3067)
- reliable-18x Contact (3119)

`WithClientConnectionAddr` keeps `cfg.Bind`: it is the socket, not an
advertisement. The TLS ephemeral-source-port branch keeps `host + ":0"` off the
bind host for the same reason.

### Media

`media.MediaSession` carries `ExternalIP`, used for the SDP `c=` line only
(`media_session.go:303`). Set it from `advMediaIP` at both session
construction sites: `Start` (718) and `initCall` (session.go:55).

The `o=` line keeps `Laddr.IP`, so sipmaid rewrites it on outbound bodies at
the two `LocalSDP()` call sites. The rewrite carries the addrtype token with
the address: `LocalSDP` builds both lines through diago's own
`generateSDPForAudio`, which derives `IP4`/`IP6` per line from the address it
was handed (`media_session.go:1161`, `sdpIP` at `:1243`), so replacing the
address alone on an IPv6-bound endpoint advertising IPv4 emits
`o=... IN IP6 203.0.113.9`. Verified by probe:

| bind | advertise_media | generated | after rewrite |
|---|---|---|---|
| `127.0.0.1` | — | `o=… IN IP4 127.0.0.1` | unchanged |
| `::1` | — | `o=… IN IP6 ::1` | unchanged |
| `::1` | `203.0.113.9` | `o=… IN IP6 ::1` | `o=… IN IP4 203.0.113.9` |
| `127.0.0.1` | `2001:db8::1` | `o=… IN IP4 127.0.0.1` | `o=… IN IP6 2001:db8::1` |

The rewrite is a no-op when `advMediaIP` equals the bind host.

### Wildcard bind

Found while building the e2e case, and fixed here: `bind=0.0.0.0:<port>` never
worked. A wildcard UDP listen opens a dual-stack socket whose local address
reads `[::]:port`, which is the key sipgo's transport pool registers, while
`Start` polled the pool for the literal `0.0.0.0:port`. The poll timed out and
the endpoint failed to start, so the `bind=0.0.0.0` form the README documented
was unusable.

`Start` now keys the readiness poll and the client's connection address on the
address the listener itself reported (sipgo's `ListenReadyFuncCtxValue` already
delivered it; the callback discarded it). No assumption about dual-stack, so a
host with IPv6 disabled — where the same listener reports `0.0.0.0:port` —
works unchanged.

Making a wildcard bind start also made an unreachable code path reachable: it
would advertise the literal wildcard. Probe of `bind=0.0.0.0:0` with no
attributes, before this was closed:

```
Via:     SIP/2.0/UDP 0.0.0.0:56507;branch=...
Contact: <sip:uac@0.0.0.0:56507>
c=IN IP4 0.0.0.0
o=- ... IN IP6 ::
```

So a wildcard bind now **requires** `advertise_sip`; `Start` and `validate`
both refuse it otherwise, and `advertise_media` defaults to the advertised SIP
host (never the wildcard) when that is an address. Deriving a routable local IP
automatically stays out of scope — naming the address is the supported answer,
and a hard error at start beats an unroutable Contact on the wire.

### Out of scope

- IPv6 media beyond SDP syntax. The generated body is family-correct on both
  lines, but no scenario exercises an IPv6 media path end to end.
- `capture.go` keeps its `d.cfg.Bind` fallback: the pcap records the wire
  address, not the advertised one.
- The `validate` duplicate-bind check stays keyed on `Bind`.
- Media mode `none | sdp-only | rtp`.

## Phases

1. **Plumbing.** `types.Participant.AdvertiseSIP` / `AdvertiseMedia`, parser
   cases, `resolveParticipants` entries (so `{var}` works for a per-host run),
   validation that the values parse as `host[:port]` and as an IP.
2. **Signaling.** Resolve `advHost` / `advPort` in `Start`; convert the six
   signaling sites. Depends on 1.
3. **Media.** `ExternalIP` at both construction sites plus the `o=` rewrite.
   Depends on 1.
4. **Tests and docs.** Unit tests on the parsers and the origin rewrite, wire
   tests asserting the advertised Via/Contact/SDP a peer actually receives, an
   e2e scenario on the DUT (wildcard bind + advertised SIP and media,RTP
   through rtpengine), README attribute table. Depends on 2 and 3.
