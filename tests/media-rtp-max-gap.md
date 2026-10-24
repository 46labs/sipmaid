```mermaid
sequenceDiagram
  %% @name media-rtp-max-gap
  %% @description Steady RTP both ways: no interval between received packets, or from the last one to the media's end, over 200ms
  %% @tags media, rtp
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 1s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media both rtp_max_gap=200ms
  Note over UAC,UAS: Steady RTP

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
