```mermaid
sequenceDiagram
  %% @name tls-conn-carryover
  %% @description Regression case for the TLS connection-carryover bug — two IDENTICAL tiers isolate connection reuse from load. Tier 1 passes, tier 2 fails 100% until the evict+redial fix lands.
  %% @tags dut, bench, tls, regression
  %% @timeout 60s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls tls_insecure=true
  %% @media.codec PCMU
  %% @from random +1NXXNXXXXXX
  %% @to random +1NXXNXXXXXX
  %% @tier cps=20 concurrency=120 duration=8s
  %% @tier cps=20 concurrency=120 duration=8s

  participant UAC
  participant DUT
  participant UAS

  %% @header From-User: {from}
  %% @header To-User: {to}
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 3s
  Note over UAC,UAS: hold — also spans the DUT idle timer mid-dialog

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
