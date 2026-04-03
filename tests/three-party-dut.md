```mermaid
sequenceDiagram
  %% @name three-party-dut
  %% @description Call through a DUT (proxy/PBX)
  %% @tags smoke, dut
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:15070

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  UAC->>DUT: INVITE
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
