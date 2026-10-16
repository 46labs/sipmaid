```mermaid
sequenceDiagram
  %% @name media-cn
  %% @description Both sides run cn=true: the offer and answer carry CN (PT 13, RFC 3389), audio still flows on PCMU, and CN sent in silence arrives at each side.
  %% @tags media, cn
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp cn=true
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp cn=true
  %% @media.send_cn true

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  %% @assert.sdp.cn present
  UAS->>UAC: 200 OK
  %% @assert.sdp.cn present
  UAC->>UAS: ACK

  %% @media sendrecv 4s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @assert.media both rtp_codec=PCMU
  Note over UAC,UAS: Audio on PCMU, not CN

  %% A re-INVITE renders from a fork; CN stays on both sides.
  %% @timeout 5s
  UAS->>UAC: INVITE
  %% @assert.sdp.cn present
  UAC->>UAS: 200 OK
  %% @assert.sdp.cn present
  UAS->>UAC: ACK

  %% @media sendrecv 2s
  %% @assert.media both cn_generated
  %% @assert.media both cn_present
  Note over UAC,UAS: Silence: CN both ways

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
