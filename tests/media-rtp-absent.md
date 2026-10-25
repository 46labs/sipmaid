```mermaid
sequenceDiagram
  %% @name media-rtp-absent
  %% @description A hold carries no RTP either way (RFC 3264 §8.4): with cn=true on both sides, neither the holder nor the held fills it with comfort noise, and media resumes after.
  %% @tags media, cn, hold
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp cn=true
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp cn=true

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @assert.media both bidirectional
  Note over UAC,UAS: Audio both ways

  %% @timeout 5s
  %% @sdp.direction sendonly
  UAS->>UAC: INVITE
  UAC->>UAS: 200 OK
  %% @assert.sdp.direction equals recvonly
  UAS->>UAC: ACK

  %% @media sendrecv 2s
  %% @assert.media both rtp_absent
  Note over UAC,UAS: Held, nothing sent either way

  %% @timeout 5s
  %% @sdp.direction sendrecv
  UAS->>UAC: INVITE
  UAC->>UAS: 200 OK
  %% @assert.sdp.direction equals sendrecv
  UAS->>UAC: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @assert.media both bidirectional
  Note over UAC,UAS: Resumed, audio both ways

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
