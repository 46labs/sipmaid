```mermaid
sequenceDiagram
  %% @name reinvite-cancel
  %% @description CANCEL of a pending re-INVITE (RFC 3261 9.1): 487 to the re-INVITE, and the dialog survives: the next re-INVITE is answered.
  %% @tags signaling, reinvite, cancel
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% A CANCEL waits for a provisional (RFC 3261 9.1).
  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying
  UAC->>UAS: CANCEL
  UAS-->>UAC: 200 OK
  %% @assert.header CSeq equals 2 CANCEL
  UAS-->>UAC: 487 Request Terminated
  %% @assert.header CSeq equals 2 INVITE
  UAC->>UAS: ACK

  %% The dialog survives: a new re-INVITE is answered.
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.header CSeq equals 3 INVITE
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
