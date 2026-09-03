```mermaid
sequenceDiagram
  %% @name three-party-dut
  %% @description Call through a DUT (proxy/PBX). Targets the DUT this repo ships: bring it up with `just -f e2e/justfile test` or `docker compose -f e2e/compose.yaml up -d --wait`.
  %% @tags smoke, dut
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp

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
