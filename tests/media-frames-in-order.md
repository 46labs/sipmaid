```mermaid
sequenceDiagram
  %% @name media-frames-in-order
  %% @description frames_in_order on G.711: the labelled frames, held from early media through the answer, arrive each the frame after the one before, across the answer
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
  %% @media.play UAS=audio/frames-1s.wav
  %% @media.hold UAS
  %% @assert.media UAC frames_in_order
  Note over UAC,UAS: Early media, held

  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 1s
  %% @assert.media UAC frames_in_order
  Note over UAC,UAS: After the answer, the held frames go on

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
