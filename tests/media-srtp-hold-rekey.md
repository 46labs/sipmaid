```mermaid
sequenceDiagram
  %% @name media-srtp-hold-rekey
  %% @description @srtp.rekey: an SDES call held with a=inactive and resumed, each re-INVITE re-keying through a fork; SRTCP keeps flowing and SRTP resumes under the new keys
  %% @timeout 40s
  %% @srtp.rekey true
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp srtp=sdes
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp srtp=sdes

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  %% @assert.sdp.crypto contains AES_CM_128_HMAC_SHA1_80
  %% @assert.sdp.crypto format rfc4568
  UAS-->>UAC: 100 Trying
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 1s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media both bidirectional srtp_secure
  Note over UAC,UAS: Before hold

  %% @sdp.direction inactive
  UAC->>UAS: INVITE
  %% @assert.sdp.direction equals inactive
  UAS->>UAC: 200 OK
  %% @assert.sdp.direction equals inactive
  %% @assert.sdp.crypto contains AES_CM_128_HMAC_SHA1_80
  UAC->>UAS: ACK

  %% @media sendrecv 6s
  %% @assert.media both srtcp_present
  Note over UAC,UAS: Held

  %% @sdp.direction sendrecv
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.sdp.direction equals sendrecv
  UAC->>UAS: ACK

  %% @media sendrecv 1s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media both bidirectional srtp_secure
  Note over UAC,UAS: Resumed

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
