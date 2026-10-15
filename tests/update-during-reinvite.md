```mermaid
sequenceDiagram
  %% @name update-during-reinvite
  %% @description UPDATE with an offer while a re-INVITE is open (RFC 3311 5.2): the far end answers 500 with Retry-After 0-10; once the re-INVITE completes, an UPDATE offer is admitted.
  %% @tags signaling, reinvite, update
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying

  %% A new offer while the re-INVITE's offer is unanswered (RFC 3311 5.2).
  %% @body.type application/sdp
  %% @body.file tests/fixtures/update-offer.sdp
  UAC->>UAS: UPDATE
  %% @header Retry-After: 3
  UAS->>UAC: 500 Server Internal Error
  %% @assert.header Retry-After format ^([0-9]|10)$
  %% @assert.header CSeq equals 3 UPDATE

  UAS->>UAC: 200 OK
  %% @assert.header CSeq equals 2 INVITE
  UAC->>UAS: ACK

  %% With nothing open, an UPDATE offer is admitted.
  %% @body.type application/sdp
  %% @body.file tests/fixtures/update-offer.sdp
  UAC->>UAS: UPDATE
  UAS->>UAC: 200 OK
  %% @assert.header CSeq equals 4 UPDATE

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
