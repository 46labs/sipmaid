```mermaid
sequenceDiagram
  %% @name dut-delayed-offer-no-answer
  %% @description Delayed offer left unanswered through the DUT: the UAC's ACK carries no answer (@sdp.mode none) and the DUT forwards it bodyless; the far end ends the call.
  %% @tags dut, signaling, delayed-offer
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  %% @sdp.mode delayed
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.body.content equals

  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.sdp.codec contains PCMU

  %% The answer the 200's offer is owed is withheld; the DUT must
  %% forward the ACK without inventing one.
  %% @sdp.mode none
  UAC->>DUT: ACK
  %% @assert.body.content equals
  DUT->>UAS: ACK
  %% @assert.body.content equals

  UAS->>DUT: BYE
  DUT->>UAC: BYE
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
```
