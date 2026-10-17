```mermaid
sequenceDiagram
  %% @name media-cn-declined
  %% @description The UAC offers CN (cn=true), the UAS does not run cn=true: the answer leaves CN out and audio flows on PCMU.
  %% @tags media, cn
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp cn=true
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  %% @assert.sdp.cn present
  UAS->>UAC: 200 OK
  %% @assert.sdp.cn absent
  UAC->>UAS: ACK

  %% @media sendrecv 4s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @assert.media both rtp_codec=PCMU
  Note over UAC,UAS: Audio on PCMU

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
