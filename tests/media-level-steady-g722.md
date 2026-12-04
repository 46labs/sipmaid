```mermaid
sequenceDiagram
  %% @name media-level-steady-g722
  %% @description level_steady on G.722: a 1 kHz tone held from early media through the answer passes it after the answer (the first packet of a new G.722 stream reads about 0.2 dB low, so the early step does not assert it)
  %% @tags media, early-media
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp codec=g722
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp codec=g722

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
