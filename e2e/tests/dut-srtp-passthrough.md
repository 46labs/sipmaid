```mermaid
sequenceDiagram
  %% @name dut-srtp-passthrough
  %% @description SDES SRTP offered by both sides, rtpengine anchors media
  %% @tags dut, media, srtp
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls srtp=sdes tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls srtp=sdes tls_insecure=true
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.sdp.crypto contains AES_CM_128_HMAC_SHA1_80
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.sdp.crypto format rfc4568
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 3s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media UAS srtp=sdes
  %% @assert.media UAC srtp=sdes
  %% @assert.media UAS ssrc_stable
  %% @assert.media UAC ssrc_stable
  %% @assert.media both bidirectional
  %% @assert.media both srtp_secure
  Note over UAC,UAS: SRTP Media

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
