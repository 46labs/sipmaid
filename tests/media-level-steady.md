```mermaid
sequenceDiagram
  %% @name media-level-steady
  %% @description level_steady on G.711: a 1 kHz tone held from early media through the answer passes it before and after the answer
  %% @tags media, early-media
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying
  %% @sdp.preview
  UAS-->>UAC: 183 Session Progress

  %% @media sendrecv 1s
  %% @media.play UAS=audio/tone-1khz.wav
  %% @media.hold UAS
  %% @assert.media UAC level_steady=0.2dB
  Note over UAC,UAS: Early media, held

  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 1s
  %% @media.play UAS=audio/tone-1khz.wav
  %% @assert.media UAC level_steady=0.2dB rtp_continuous=15ms
  Note over UAC,UAS: After the answer, the tone goes on

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
