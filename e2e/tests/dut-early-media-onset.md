```mermaid
sequenceDiagram
  %% @name dut-early-media-onset
  %% @description Early media on a 183, then the answer: audio is heard from its first packet in both windows, both ways (cert 11610, no clipping at answer)
  %% @tags dut, media, early-media
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @sdp.preview
  UAS-->>DUT: 183 Session Progress
  DUT-->>UAC: 183 Session Progress
  %% @assert.sdp.direction equals sendrecv

  %% @media sendrecv 2s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media both bidirectional onset=100ms
  Note over UAC,UAS: Early media

  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media both bidirectional onset=100ms
  Note over UAC,UAS: After the answer

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
