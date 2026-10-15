```mermaid
sequenceDiagram
  %% @name reinvite-delayed-offer-unanswered
  %% @description A bodyless re-INVITE whose 200 offers PCMA and whose ACK leaves it unanswered: media stays on PCMU, which rtp_codec reads from the committed session, not the last SDP exchanged.
  %% @tags media, reinvite, delayed-offer
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  %% @sdp.codec PCMU
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @sdp.mode delayed
  UAC->>UAS: INVITE
  %% @sdp.codec PCMA
  UAS->>UAC: 200 OK
  %% @sdp.mode none
  UAC->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @assert.media both rtp_codec=PCMU
  Note over UAC,UAS: RTP Media

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
