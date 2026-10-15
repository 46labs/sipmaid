```mermaid
sequenceDiagram
  %% @name dut-delayed-offer-early-media
  %% @description Delayed offer with early media through the DUT: a 183 with SDP to a bodyless INVITE previews the offer (RFC 3261 13.2.1), and the DUT anchors it as one before the 200's offer and the ACK's answer.
  %% @tags dut, signaling, media, delayed-offer
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  %% @sdp.mode delayed
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.body.content equals

  %% An unreliable 183 carries the SDP explicitly; the DUT must take it as
  %% an offer (the INVITE had none), so the UAC sees an rtpengine port.
  %% @body.type application/sdp
  %% @body.file tests/fixtures/update-offer.sdp
  UAS->>DUT: 183 Session Progress
  DUT->>UAC: 183 Session Progress
  %% @assert.body.content contains m=audio 300

  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.body.content contains m=audio 300
  UAC->>DUT: ACK
  DUT->>UAS: ACK
  %% @assert.body.content contains m=audio 300

  %% @media sendrecv 3s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.verify both
  %% @assert.media both bidirectional
  Note over UAC,UAS: RTP Media

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
