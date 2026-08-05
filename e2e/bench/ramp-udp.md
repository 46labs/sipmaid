```mermaid
sequenceDiagram
  %% @name ramp-udp
  %% @description UDP load ramp through the DUT — the control for the TLS ramps
  %% @tags dut, bench, udp
  %% @timeout 120s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU
  %% @from random +1NXXNXXXXXX
  %% @to random +1NXXNXXXXXX
  %% @tier cps=20 concurrency=120 duration=8s
  %% @tier cps=40 concurrency=240 duration=8s
  %% @tier cps=80 concurrency=480 duration=8s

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
