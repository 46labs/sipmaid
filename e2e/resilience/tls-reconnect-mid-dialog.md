```mermaid
sequenceDiagram
  %% @name tls-reconnect-mid-dialog
  %% @description Holds a TLS dialog across a DUT-initiated connection teardown, then requires the BYE to still go through. The adversarial DUT recycles connections every 10s, so the 25s hold guarantees the trunk dies underneath a live dialog — the Microsoft Teams failure mode (bare FIN at ~120s idle, no close_notify).
  %% @tags dut, resilience, tls, recycle
  %% @timeout 60s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5071 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls tls_insecure=true

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 10s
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

  %% @media sendrecv 25s
  Note over UAC,UAS: idle 25s — outlives the DUT's 10s connection lifetime

  %% @timeout 10s
  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
