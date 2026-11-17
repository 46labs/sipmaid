```mermaid
sequenceDiagram
  %% @name offer-retry-after-challenge
  %% @description A UAS that challenges an INVITE answers the retry from the retry's offer: the 401 voids the first offer (RFC 3264 §5.6), so a sendonly INVITE retried inactive is answered inactive
  %% @timeout 10s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp auth_user=alice auth_pass=secret
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @sdp.direction sendonly
  UAC->>UAS: INVITE
  %% @header WWW-Authenticate: Digest realm="sipmaid", nonce="n1", qop="auth", algorithm=MD5
  UAS->>UAC: 401 Unauthorized
  UAC->>UAS: ACK
  %% @sdp.direction inactive
  UAC->>UAS: INVITE
  %% @assert.sdp.direction equals inactive
  UAS->>UAC: 200 OK
  %% @assert.sdp.direction equals inactive
  UAC->>UAS: ACK
  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
