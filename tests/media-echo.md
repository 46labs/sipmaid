```mermaid
sequenceDiagram
  %% @name media-echo
  %% @description @media.echoMode: the UAS writes back each packet it reads, and the UAC must get them all. Received-RTP checks read through the echo readers instead of starting a competing one, and the readers end with their step and leave the session readable, so the next echo step and the next step's recording get every packet.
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

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.echoMode true
  %% @assert.media both bidirectional ssrc_stable
  Note over UAC,UAS: Echo

  %% A second echo step reads the session the first one stopped.
  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.echoMode true
  %% @assert.media both bidirectional
  Note over UAC,UAS: Echo again

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.verify both
  Note over UAC,UAS: Playback after the echo

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
