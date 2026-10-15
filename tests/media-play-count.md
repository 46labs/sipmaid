```mermaid
sequenceDiagram
  %% @name media-play-count
  %% @description @media.playCount under @media.verify: the far end records the plays back to back (no RTP flows in the second between them) and the window cuts the last, so verify compares against that. Then received-RTP checks alone, with no verify, read RTP themselves.
  %% @tags media
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% 1.5s tones three times in a 5s window: the third is cut short.
  %% @media sendrecv 5s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.playCount 3
  %% @media.verify both
  Note over UAC,UAS: Repeated playback

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @assert.media both bidirectional ssrc_stable ssrc_nonzero
  Note over UAC,UAS: Received RTP without verify

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
