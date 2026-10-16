```mermaid
sequenceDiagram
  %% @name media-onset
  %% @description Audio is heard within 60ms of the peer sending it, both ways: no clipping at the start
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media both onset=60ms
  Note over UAC,UAS: Sound from the first packet

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
