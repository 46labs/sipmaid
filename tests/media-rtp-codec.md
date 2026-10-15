```mermaid
sequenceDiagram
  %% @name media-rtp-codec
  %% @description The codec RTP carries, checked on the wire: the offer narrows to PCMA, and rtp_codec alone on the media step proves both sides send and receive PCMA.
  %% @tags media
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  %% @sdp.codec PCMA
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @assert.media both rtp_codec=PCMA
  Note over UAC,UAS: RTP Media

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
