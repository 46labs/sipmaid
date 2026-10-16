```mermaid
sequenceDiagram
  %% @name media-rtcp-off
  %% @description rtcp=off sends no RTCP: the peer receives none while it still sends its own (the silent trunk of cert 11367)
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp rtcp=off

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 6s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.playCount 4
  %% @assert.media UAC rtcp_absent
  %% @assert.media UAS rtcp_present
  %% @assert.media both bidirectional
  Note over UAC,UAS: The UAS stays silent on RTCP

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
