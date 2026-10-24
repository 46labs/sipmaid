```mermaid
sequenceDiagram
  %% @name dut-reason-phrase
  %% @description A callee's 603 Network Blocked (a carrier 603+ phrase) reaches the caller through the DUT with its reason phrase unchanged
  %% @tags dut, signaling, reason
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
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 603 Network Blocked
  %% @assert.reason equals Network Blocked
  DUT->>UAS: ACK
  DUT->>UAC: 603 Network Blocked
  %% @assert.reason equals Network Blocked
  UAC->>DUT: ACK
```
