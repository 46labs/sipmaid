```mermaid
sequenceDiagram
  %% @name media-g722
  %% @description G.722 both ways: both sides offer only G722/8000, play a tone each across two media steps, and read the other's as audio (verify and energy), with one encoder and one decoder per stream for the call.
  %% @tags media
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp codec=g722
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp codec=g722

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  %% @assert.sdp.codec contains G722
  UAS->>UAC: 200 OK
  %% @assert.sdp.codec contains G722
  UAC->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.verify both
  %% @assert.media both rtp_codec=G722
  %% @assert.media both bidirectional
  Note over UAC,UAS: First tones

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.verify both
  %% @assert.media both bidirectional
  Note over UAC,UAS: Second tones, same streams

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
