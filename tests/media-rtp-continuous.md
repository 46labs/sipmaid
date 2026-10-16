```mermaid
sequenceDiagram
  %% @name media-rtp-continuous
  %% @description Each side's received RTP keeps one SSRC's sequence and timestamps continuous with arrival (RFC 3550 §5.1), across two media steps and the signaling between them. The bound is loose: unit tests run this under -race beside other packages, and a starved sender is jitter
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
  %% @assert.media both rtp_continuous=1s
  Note over UAC,UAS: First window

  UAC->>UAS: OPTIONS
  UAS->>UAC: 200 OK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media UAC rtp_continuous=1s
  %% @assert.media UAS rtp_continuous=1s
  Note over UAC,UAS: Second window

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
