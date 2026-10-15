```mermaid
sequenceDiagram
  %% @name reinvite-overlap
  %% @description A re-INVITE while the previous one awaits its ACK (RFC 3261 14.2): the far end answers 500 with Retry-After 0-10; after the held ACK a new re-INVITE is admitted.
  %% @tags signaling, reinvite
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% CSeq 2 is answered and its ACK held back, so its INVITE transaction
  %% stays open.
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.header CSeq equals 2 INVITE

  UAC->>UAS: INVITE
  %% @header Retry-After: 5
  UAS->>UAC: 500 Server Internal Error
  %% @assert.header Retry-After format ^([0-9]|10)$
  %% @assert.header CSeq equals 3 INVITE
  UAC->>UAS: ACK

  %% The held ACK for CSeq 2, then a new re-INVITE is admitted.
  UAC->>UAS: ACK
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.header CSeq equals 4 INVITE
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
