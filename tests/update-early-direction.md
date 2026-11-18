```mermaid
sequenceDiagram
  %% @name update-early-direction
  %% @description An UPDATE in an early dialog that offers inactive is answered inactive (RFC 3311 §5.2, RFC 3264 §6.1)
  %% @timeout 10s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp reliable100rel=true
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp reliable100rel=true

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS-->>UAC: 183 Session Progress
  %% @reliable
  UAC->>UAS: PRACK
  UAS->>UAC: 200 OK

  %% @sdp.direction inactive
  %% @body.part application/sdp generated
  UAC->>UAS: UPDATE
  %% @assert.sdp.direction equals inactive
  UAS->>UAC: 200 OK
  %% @assert.sdp.direction equals inactive

  UAS->>UAC: 200 OK
  UAC->>UAS: ACK
  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
