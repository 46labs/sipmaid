```mermaid
sequenceDiagram
  %% @name media-call
  %% @description Two-party call with RTP media playback and verification
  %% @tags smoke, media
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 3s
  %% @media.play audio/reference.wav
  %% @media.verify both
  Note over UAC,UAS: RTP Media

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
