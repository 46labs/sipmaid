```mermaid
sequenceDiagram
  %% @name media-early-preview-delayed
  %% @description A preview on the 183 to a bodyless INVITE carries the offer the 200 will make; nothing starts until the ACK answers it
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp rtcp_mux=true

  participant UAC
  participant UAS

  %% @timeout 5s
  %% @sdp.mode delayed
  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying
  %% @sdp.preview
  UAS-->>UAC: 183 Session Progress
  %% @assert.sdp.rtcp-mux present
  UAS->>UAC: 200 OK
  %% @assert.sdp.rtcp-mux present
  UAC->>UAS: ACK

  %% @media sendrecv 1s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media both bidirectional onset=60ms
  Note over UAC,UAS: Media after the ACK's answer

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
