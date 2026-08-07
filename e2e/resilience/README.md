# e2e Resilience Scenarios

Scenarios that prove sipmaid survives a proxy tearing a TLS trunk down
underneath a live dialog. They run against a **second, adversarial DUT**
(`opensips-recycle`) that recycles connections every 10s.

```
just -f e2e/justfile resilience                            # every scenario here
just -f e2e/justfile resilience tls-reconnect-mid-dialog.md
```

The adversarial DUT listens on **5070/5071** so it never collides with the
normal DUT, and sits behind a compose profile so `up -d` and the smoke suite
never start it. Its routing is the same `routes.cfg` the normal DUT includes —
the routes key on `$(socket_in(proto))`, not on a listen port, so the two
instances share them verbatim and differ only in globals.

## Scenarios

| File | Holds | Verifies |
|---|---|---|
| `tls-reconnect-mid-dialog.md` | 25s | The DUT kills the connection at 10s; the BYE at 25s must still be delivered. |

## Why opensips is a faithful adversary

Microsoft Teams closes idle Direct Routing connections at ~120s with a **bare
TCP FIN and no TLS `close_notify`**, followed by an RST (measured in the packet
capture on 46labs/pee#572). opensips expiring a connection on
`tcp_connection_lifetime` does exactly the same — verified with tcpdump inside
the container:

```
5071 > client: Flags [F.], length 0     <- bare FIN, no preceding TLS record
client > 5071: Flags [P.], length 24    <- our close_notify, too late
5071 > client: Flags [R]                <- RST
```

Same shape, so no purpose-built connection killer is needed for this case.

## The wildcard-bind trap

This lane exists partly because chasing it uncovered why connection failures in
this rig used to be unrecoverable.

sipgo pools a client connection under the address it was asked to dial, but its
read loop deletes the pool entry under the socket's **resolved remote** address
(`transport_tls.go`: `readConnection(c, c.LocalAddr().String(),
c.RemoteAddr().String(), ...)`). Those are normally the same string. They are
**not** the same when the dialled address is a wildcard: `connect(0.0.0.0)`
lands on `127.0.0.1`, so the insert key is `0.0.0.0:<port>` and the delete key
is `127.0.0.1:<port>`. Cleanup misses, the dead connection stays pooled, and
every later request is handed a corpse.

A DUT bound to `0.0.0.0` advertises `0.0.0.0` in Record-Route/Contact, which is
what puts the harness on that path. Both DUT configs therefore bind loopback
explicitly. With that fixed, sipgo evicts and re-dials on its own — the scenario
here passes without any change to sipmaid's send path.

**This is not a Teams exposure.** `Addr.String()` prefers the resolved IP when
one is present and `ClientRequestConnection` resolves before keying, so a
hostname destination keys on the resolved IP and matches the socket's remote.
The mismatch needs a wildcard address, which no real peer advertises.

## An important limitation

`tcp_connection_lifetime` is an **idle** timer, refreshed by traffic — a
connection under continuous load never expires. Confirmed from this rig's own
logs: with `lifetime=1`, a connection survived nine seconds of unbroken 20 CPS
and died the instant the tier drained.

So this lane covers *"the connection died while idle and the next request must
recover"*. It does **not** cover *"the connection died with N transactions in
flight"* — the case where sipgo's `TCPConnection.Close()` force-zeroes the
refcount and takes every in-flight transaction down with it. An idle timer
cannot produce that; it needs something that severs a live connection on demand.
Not built.
