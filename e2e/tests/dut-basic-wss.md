```mermaid
sequenceDiagram
  %% @name dut-basic-wss
  %% @description Browser-style call through DUT over WSS (RFC 7118): Origin on the upgrade, Via WSS, Contact transport=ws, in-dialog BYE back over the client's connection
  %% @tags dut, signaling, wss
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15064 transport=wss tls_insecure=true origin=https://portal.test
  %% @participant.DUT type=passthrough target=127.0.0.1:5063 transport=wss
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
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

  UAS->>DUT: BYE
  DUT->>UAC: BYE
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
```
