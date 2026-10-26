```mermaid
sequenceDiagram
  %% @name dut-hold-rtp-absent
  %% @description A hold through the DUT carries no RTP either way: rtpengine relays only what the holder sends (RFC 3264 §8.4), injecting no comfort noise or silence, and media resumes after.
  %% @tags dut, media, cn, hold, reinvite
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp cn=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp cn=true

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @assert.media both bidirectional
  Note over UAC,UAS: Audio both ways through rtpengine

  %% @sdp.direction sendonly
  UAS->>DUT: INVITE
  DUT-->>UAS: 100 Trying
  DUT->>UAC: INVITE
  %% @assert.sdp.direction equals sendonly
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
  %% @assert.sdp.direction equals recvonly
  UAS->>DUT: ACK
  DUT->>UAC: ACK

  %% @media sendrecv 2s
  %% @assert.media both rtp_absent
  Note over UAC,UAS: Held, nothing relayed or injected either way

  %% @sdp.direction sendrecv
  UAS->>DUT: INVITE
  DUT-->>UAS: 100 Trying
  DUT->>UAC: INVITE
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
  %% @assert.sdp.direction equals sendrecv
  UAS->>DUT: ACK
  DUT->>UAC: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @assert.media both bidirectional
  Note over UAC,UAS: Resumed, audio both ways

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
