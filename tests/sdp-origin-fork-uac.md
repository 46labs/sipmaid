```mermaid
sequenceDiagram
  %% @name sdp-origin-fork-uac
  %% @description A forked INVITE: branch b, answered after branch a's UPDATE, re-offers the INVITE's SDP at the INVITE's o= version, since branch b never received the UPDATE (RFC 3264 §8)
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp reliable100rel=true
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp reliable100rel=true

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS-->>UAC: 183 Session Progress
  %% @reliable
  %% @branch a
  UAC->>UAS: PRACK
  UAS->>UAC: 200 OK

  %% Branch a goes inactive both ways; branch b never sees this exchange.
  %% @sdp.direction inactive
  %% @body.part application/sdp generated
  UAC->>UAS: UPDATE
  %% @sdp.direction inactive
  UAS->>UAC: 200 OK

  %% @sdp.preview
  UAS-->>UAC: 183 Session Progress
  %% @branch b
  UAS->>UAC: 200 OK
  %% @branch b
  UAC->>UAS: ACK

  %% The origin check compares with the last SDP of either branch, so the
  %% golden pins the versions: this sendrecv re-offer, the INVITE's SDP,
  %% carries the INVITE's version. Branch b's answer follows branch b's
  %% session, not the inactive branch a's UPDATE set.
  %% @sdp.direction sendrecv
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.sdp.direction equals sendrecv
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
