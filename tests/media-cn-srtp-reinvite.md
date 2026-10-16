```mermaid
sequenceDiagram
  %% @name media-cn-srtp-reinvite
  %% @description An SDES call set up without CN adds it by re-INVITE: both sides keep their keys, and CN then flows both ways.
  %% @tags media, cn, srtp
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp srtp=sdes cn=true
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp srtp=sdes cn=true
  %% @media.send_cn true

  participant UAC
  participant UAS

  %% @timeout 5s
  %% @sdp.codec PCMU
  UAC->>UAS: INVITE
  %% @assert.sdp.cn absent
  UAS->>UAC: 200 OK
  %% @assert.sdp.cn absent
  UAC->>UAS: ACK

  %% @timeout 5s
  UAC->>UAS: INVITE
  %% @assert.sdp.cn present
  UAS->>UAC: 200 OK
  %% @assert.sdp.cn present
  UAC->>UAS: ACK

  %% @media sendrecv 2s
  %% @assert.media both cn_generated
  %% @assert.media both cn_present
  Note over UAC,UAS: CN both ways after the re-INVITE

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
