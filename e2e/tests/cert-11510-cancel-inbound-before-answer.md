```mermaid
sequenceDiagram
  %% @name cert-11510-cancel-inbound-before-answer
  %% @description Cert §11.5 11510 · P1 · Both · Auto A — PSTN cancels inbound before answer. Library item #26 `assert_clean_cancel_flow`: SBC sends CANCEL, gets 200, processes 487, sends ACK. UX no-toast → live.
  %% @tags dut, cert, 11510, cancel, library-26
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
