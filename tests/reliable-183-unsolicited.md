```mermaid
sequenceDiagram
  %% @name reliable-183-unsolicited
  %% @description Reliable 183 to an INVITE that did not advertise 100rel (RFC 3262 §3 SHOULD NOT), sent with @allow_illegal; the UAC PRACKs it.
  %% @tags signaling, 100rel
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp reliable100rel=true
  %% @media.codec PCMU

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  %% @assert.header Supported absent
  %% @assert.header Require absent

  UAS->>UAC: 183 Session Progress
  %% @reliable
  %% @allow_illegal
  %% @assert.header RSeq present
  %% @assert.header Require contains 100rel
  %% @assert.sdp.codec contains PCMU

  UAC->>UAS: PRACK
  UAS->>UAC: 200 OK
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
