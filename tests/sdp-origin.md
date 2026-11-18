```mermaid
sequenceDiagram
  %% @name sdp-origin
  %% @description Each side's o= keeps its session ID and version while its SDP repeats and goes one version ahead when it changes (RFC 3264 §8)
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying
  %% @sdp.preview
  UAS-->>UAC: 183 Session Progress
  UAS->>UAC: 200 OK
  %% @assert.sdp.origin same
  UAC->>UAS: ACK

  %% A re-offer that changes nothing, and its answer, keep the version.
  UAC->>UAS: INVITE
  %% @assert.sdp.origin same
  UAS->>UAC: 200 OK
  %% @assert.sdp.origin same
  UAC->>UAS: ACK

  %% A hold changes both descriptions: each goes one version ahead.
  %% @sdp.direction sendonly
  UAC->>UAS: INVITE
  %% @assert.sdp.origin next
  %% @assert.sdp.direction equals sendonly
  UAS->>UAC: 200 OK
  %% @assert.sdp.origin next
  %% @assert.sdp.direction equals recvonly
  UAC->>UAS: ACK

  %% So does the resume.
  %% @sdp.direction sendrecv
  UAC->>UAS: INVITE
  %% @assert.sdp.origin next
  UAS->>UAC: 200 OK
  %% @assert.sdp.origin next
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
