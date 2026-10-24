```mermaid
sequenceDiagram
  %% @name dut-header-excludes
  %% @description Option and event tokens cross the DUT without one being added: no 100rel in the relayed Supported, no refer in the relayed Allow-Events
  %% @tags dut, signaling, headers
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  %% @header Supported: timer, replaces
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.header Supported excludes 100rel
  %% @assert.header Supported contains timer
  %% @header Allow-Events: talk, hold
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.header Allow-Events excludes refer
  %% @assert.header Allow-Events contains hold
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
