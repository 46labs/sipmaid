```mermaid
sequenceDiagram
  %% @name sdp-origin-replaced
  %% @description A generated SDP that the step's own body replaces is not sent, so it uses up no o= version (RFC 3264 §8)
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% A hold whose SDP the step's own body replaces: no SDP goes out.
  %% @sdp.direction sendonly
  %% @body.type text/plain
  %% @body.content unsupported body
  UAC->>UAS: INVITE
  UAS->>UAC: 415 Unsupported Media Type
  UAC->>UAS: ACK

  %% So a re-offer of the first SDP keeps its version.
  UAC->>UAS: INVITE
  %% @assert.sdp.origin same
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
