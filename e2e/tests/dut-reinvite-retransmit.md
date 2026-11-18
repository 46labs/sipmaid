```mermaid
sequenceDiagram
  %% @name dut-reinvite-retransmit
  %% @description A re-INVITE and its exact copy 1ms later through the DUT: the DUT absorbs the copy as a retransmission, relays one re-INVITE, and the call gets one 200.
  %% @tags dut, signaling, reinvite, retransmit
  %% @timeout 25s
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
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% The DUT's repeat of its 100 for the copy is dropped as a
  %% retransmission, so one 100 is scripted.
  UAC->>DUT: INVITE
  %% @retransmit delay=1ms
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.copies 1
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.header CSeq equals 2 INVITE
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
