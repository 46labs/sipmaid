```mermaid
sequenceDiagram
  %% @name ramp-tls
  %% @description TLS load ramp through the DUT — the TLS counterpart to ramp-udp
  %% @tags dut, bench, tls
  %% @timeout 180s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls tls_insecure=true
  %% @media.codec PCMU
  %% @from random +1NXXNXXXXXX
  %% @to random +1NXXNXXXXXX
  %% @tier cps=10 concurrency=60 duration=15s
  %% @tier cps=20 concurrency=120 duration=15s
  %% @tier cps=40 concurrency=240 duration=15s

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
  Note over UAC,UAS: hold — sets in-flight concurrency (CPS × 3s)

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
