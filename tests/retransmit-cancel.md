```mermaid
sequenceDiagram
  %% @name retransmit-cancel
  %% @description A CANCEL and its copy: the UAS's CANCEL transaction absorbs the copy, and the INVITE ends 487 once.
  %% @tags signaling, cancel, retransmit
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% A CANCEL waits for a provisional (RFC 3261 9.1).
  UAC->>UAS: INVITE
  UAS-->>UAC: 180 Ringing
  UAC->>UAS: CANCEL
  %% @retransmit
  UAC->>UAS: CANCEL
  %% @assert.copies 2
  UAS-->>UAC: 200 OK
  %% @assert.header CSeq equals 1 CANCEL
  UAS-->>UAC: 487 Request Terminated
  UAC->>UAS: ACK
```
