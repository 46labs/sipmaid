```mermaid
sequenceDiagram
  %% @name dut-cancel-inbound-before-answer
  %% @description Caller cancels an inbound call before answer: CANCEL, 200 to CANCEL, 487 to the INVITE, ACK.
  %% @tags dut, cancel, library-26
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% v0.1.25: sibling of dut-cancel.md; kept for cert ID traceability.
  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 180 Ringing
  DUT-->>UAC: 180 Ringing

  UAC->>DUT: CANCEL
  DUT-->>UAC: 200 OK
  DUT->>UAS: CANCEL
  %% sipgo autohandles 200 OK to CANCEL — mirroring dut-cancel.md.
  UAS->>DUT: 487 Request Terminated
  DUT-->>UAC: 487 Request Terminated
  UAC->>DUT: ACK
  DUT->>UAS: ACK
```
