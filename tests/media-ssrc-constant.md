```mermaid
sequenceDiagram
  %% @name media-ssrc-constant
  %% @description An SDES call held and resumed keeps one SSRC each way for the whole call, signaling between the media steps included.
  %% @tags media, ssrc, srtp
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp srtp=sdes
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp srtp=sdes

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @assert.media both ssrc_constant
  Note over UAC,UAS: Before the hold

  %% @timeout 5s
  %% @sdp.direction inactive
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @timeout 5s
  %% @sdp.direction sendrecv
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @assert.media both ssrc_constant
  %% @assert.media both ssrc_stable
  Note over UAC,UAS: After the resume, one SSRC since the call began

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
