```mermaid
sequenceDiagram
  %% @name reinvite-delayed-offer
  %% @description Bodyless re-INVITE (RFC 3261 14.1, 13.2.1): the offer rides the 200, the answer the ACK, and media moves to the codec they agree on.
  %% @tags signaling, delayed-offer, reinvite, media
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.sdp.codec contains PCMU
  UAC->>UAS: ACK

  %% The re-INVITE carries no SDP. The UAS offers PCMA only in its 200,
  %% and the UAC answers it in the ACK. The UAS switches media when that
  %% answer arrives, the UAC once it sends it.
  %% @timeout 5s
  %% @sdp.mode delayed
  UAC->>UAS: INVITE
  %% @sdp.codec PCMA
  UAS->>UAC: 200 OK
  %% @assert.sdp.codec contains PCMA
  %% @assert.sdp.codec absent PCMU
  UAC->>UAS: ACK

  %% Audio both ways over the PCMA session proves the ACK carried the
  %% answer and both sides applied it. (An assertion on the ACK would read
  %% the UAS's last received message, which between two controlled
  %% endpoints may still be the re-INVITE.)
  %% @media sendrecv 3s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.verify both
  %% @assert.media both bidirectional
  %% @assert.media both rtp_codec=PCMA
  Note over UAC,UAS: RTP Media

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
