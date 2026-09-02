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

  %% The answer rides the ACK. Nothing is asserted on it here: a request
  %% step between two controlled endpoints is not expected on the
  %% receiver, so the runner neither evaluates assertions on this step
  %% nor drives the UAS receive path in time to observe it. The answer
  %% and the resulting two-way RTP are covered by
  %% TestDelayedOfferINVITE (pkg/endpoint) and, against a DUT, by
  %% e2e/tests/dut-delayed-offer.md.pending.
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
