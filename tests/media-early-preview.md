```mermaid
sequenceDiagram
  %% @name media-early-preview
  %% @description A 183 carries the answer as an early-media preview: audio flows both ways before the 200 and on after it, heard from its first packet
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
  %% @assert.sdp.direction equals sendrecv

  %% @media sendrecv 1s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media both bidirectional onset=60ms
  Note over UAC,UAS: Early media

  UAS->>UAC: 200 OK
  %% @assert.sdp.direction equals sendrecv
  UAC->>UAS: ACK

  %% @media sendrecv 1s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media both bidirectional onset=60ms
  Note over UAC,UAS: After the answer

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
