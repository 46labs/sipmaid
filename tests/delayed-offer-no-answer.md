```mermaid
sequenceDiagram
  %% @name delayed-offer-no-answer
  %% @description Delayed offer left unanswered: bodyless INVITE, offer in the 200, ACK without the answer (@sdp.mode none, RFC 3264 4 breach); the far end ends the call.
  %% @tags signaling, delayed-offer
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant UAS

  %% @timeout 5s
  %% @sdp.mode delayed
  UAC->>UAS: INVITE

  UAS->>UAC: 200 OK
  %% @assert.sdp.codec contains PCMU

  %% The ACK the offer is owed goes out without it. Nothing later
  %% carries an answer, so no media arms on either side.
  %% @sdp.mode none
  UAC->>UAS: ACK

  UAS->>UAC: BYE
  UAC->>UAS: 200 OK
```
