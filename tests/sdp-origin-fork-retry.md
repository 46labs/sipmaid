```mermaid
sequenceDiagram
  %% @name sdp-origin-fork-retry
  %% @description An INVITE retried after a 401 forks: branch b's changed re-offer goes one o= version ahead of the retry it received, not of the challenged INVITE (RFC 3264 §8)
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp auth_user=alice auth_pass=secret
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  %% @header WWW-Authenticate: Digest realm="sipmaid", nonce="n1", qop="auth", algorithm=MD5
  UAS->>UAC: 401 Unauthorized
  UAC->>UAS: ACK

  %% The retry changes the SDP, and it is what every branch receives.
  %% @sdp.direction inactive
  UAC->>UAS: INVITE
  %% @assert.header Authorization contains Digest
  UAS-->>UAC: 180 Ringing
  %% @branch a
  UAS-->>UAC: 180 Ringing
  %% @branch b
  UAS->>UAC: 200 OK
  %% @branch b
  UAC->>UAS: ACK

  %% @sdp.direction sendrecv
  UAC->>UAS: INVITE
  %% @assert.sdp.origin next
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
