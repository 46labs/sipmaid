```mermaid
sequenceDiagram
  %% @name dut-delayed-offer
  %% @description Delayed offer through the DUT (RFC 3261 13.2.1): bodyless INVITE in, offer in the 200, answer in the ACK, media anchored both ways.
  %% @tags dut, signaling, media, delayed-offer
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  %% @sdp.mode delayed
  UAC->>DUT: INVITE

  DUT-->>UAC: 100 Trying

  %% The DUT must forward the bodyless INVITE rather than answering it,
  %% rejecting it, or filling in an offer of its own. An empty expected
  %% value asserts the body is empty, which is the defining requirement
  %% of the cell: a DUT that forwards SDP here has converted the call to
  %% early offer.
  DUT->>UAS: INVITE
  %% @assert.body.content equals

  %% The offer originates at the far end and travels back through the
  %% DUT, which must anchor it: the port the UAC sees has to be the
  %% media engine's (30000-30099), never the UAS's own.
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.sdp.direction sendrecv
  %% @assert.sdp.codec contains PCMU
  %% @assert.body.content contains m=audio 300

  %% The answer rides the ACK and the DUT must carry it through, with
  %% the same anchoring applied in the opposite direction.
  UAC->>DUT: ACK
  DUT->>UAS: ACK
  %% @assert.sdp.direction sendrecv
  %% @assert.body.content contains m=audio 300

  %% Two-way audio is the end-to-end proof: it requires the UAC to have
  %% applied the 200's offer, the UAS to have applied the ACK's answer,
  %% and the DUT to have anchored both.
  %% @media sendrecv 3s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media both bidirectional
  Note over UAC,UAS: RTP Media

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
