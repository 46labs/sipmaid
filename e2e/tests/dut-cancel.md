```mermaid
sequenceDiagram
  %% @name dut-cancel
  %% @description UAC cancels before UAS answers; DUT propagates CANCEL and tears rtpengine down
  %% @tags dut, signaling, cancel
  %% @timeout 15s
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
  UAS-->>DUT: 100 Trying

  UAC->>DUT: CANCEL
  DUT-->>UAC: 200 OK
  DUT->>UAS: CANCEL
  %% @assert.header CSeq contains CANCEL
  UAS-->>DUT: 487 Request Terminated
  DUT-->>UAC: 487 Request Terminated
  UAC->>DUT: ACK
  DUT->>UAS: ACK
```
