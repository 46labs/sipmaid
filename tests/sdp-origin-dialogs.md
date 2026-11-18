```mermaid
sequenceDiagram
  %% @name sdp-origin-dialogs
  %% @description Two calls from one participant on @dialog are two sessions: each has its own o= session ID, so call 2's INVITE does not repeat call 1's hold under the same ID and version (RFC 4566 §5.2, RFC 3264 §8)
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @dialog first
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @sdp.direction sendonly
  UAC->>UAS: INVITE
  %% @assert.sdp.origin next
  UAS->>UAC: 200 OK
  %% @assert.sdp.origin next
  UAC->>UAS: ACK

  %% @dialog second
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @sdp.direction sendonly
  UAC->>UAS: INVITE
  %% @assert.sdp.origin next
  UAS->>UAC: 200 OK
  %% @assert.sdp.origin next
  UAC->>UAS: ACK

  %% @dialog first
  %% @sdp.direction sendrecv
  UAC->>UAS: INVITE
  %% @assert.sdp.origin next
  UAS->>UAC: 200 OK
  %% @assert.sdp.origin next
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK

  %% @dialog second
  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
