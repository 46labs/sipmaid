```mermaid
sequenceDiagram
  %% @name cert-11422-browser-edge-inbound
  %% @description Cert §11.4 11422 · P1 · Both · Auto A (protocol) + D — Inbound call to Edge browser. Protocol-only shape; live browser separate.
  %% @tags dut, cert, 11422, browser, edge, protocol-only
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls srtp=sdes tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls srtp=sdes tls_insecure=true
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% PENDING (probed 2026-07-08): passes in isolation but fails 3/3
  %% in the full suite when run after cert-11418 — same TLS
  %% connection-cache flake pattern (opensips holds a stale TCP
  %% connection to the just-terminated UAS at :15063; new UAS
  %% binds :15063 and opensips writes to the stale socket).
  %% tcp_connection_lifetime=1 in opensips.cfg is already the
  %% minimum. Fix belongs on a follow-up DUT branch — e.g. per-test
  %% teardown that force-drops opensips's TLS connection pool, or a
  %% short inter-test cooldown in the runner.
  %% Browser UX gates are class D live/manual.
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

  %% @media sendrecv 800ms
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media both bidirectional
  Note over UAC,UAS: Inbound to Edge (protocol shape)

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
