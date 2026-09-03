```mermaid
sequenceDiagram
  %% @name delayed-offer-call
  %% @description Delayed offer (RFC 3261 13.2.1, RFC 6337 2.1 pattern 2): bodyless INVITE, offer in the 200, answer in the ACK.
  %% @tags smoke, signaling, delayed-offer
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant UAS

  %% @timeout 5s
  %% @sdp.mode delayed
  UAC->>UAS: INVITE

  %% The offer rides the 200 because the dialog is still at OfferNone
  %% with the INVITE's offer/answer cycle open. Assertions are
  %% post-message, so these read the 200 above them.
  UAS->>UAC: 200 OK
  %% @assert.sdp.direction sendrecv
  %% @assert.sdp.codec contains PCMU

  %% The answer rides the ACK.
  UAC->>UAS: ACK

  %% Audio in both directions is the end-to-end proof: it needs the UAC
  %% to have applied the offer from the 200 and the UAS to have applied
  %% the answer from the ACK. Before answer-in-ACK support the UAS armed
  %% no RTP session at all.
  %% @media sendrecv 3s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media both bidirectional
  Note over UAC,UAS: RTP Media

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
