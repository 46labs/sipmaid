```mermaid
sequenceDiagram
  %% @name dut-cancel-outbound-before-answer
  %% @description Callee side cancels an outbound call before answer: sipmaid processes CANCEL, replies 200, and relays 487 to the trunk.
  %% @tags dut, cancel, library-26
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% v0.1.25: outbound-leg dispatch landed; existing dut-cancel.md covers
  %% same shape from UAC side, kept for cert traceability.
  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAS->>DUT: INVITE
  DUT-->>UAS: 100 Trying
  DUT->>UAC: INVITE
  UAC->>DUT: 180 Ringing
  DUT-->>UAS: 180 Ringing

  UAS->>DUT: CANCEL
  DUT-->>UAS: 200 OK
  DUT->>UAC: CANCEL
  %% sipgo autohandles 200 OK to CANCEL — mirroring dut-cancel.md.
  UAC->>DUT: 487 Request Terminated
  DUT-->>UAS: 487 Request Terminated
  UAS->>DUT: ACK
  DUT->>UAC: ACK
```
