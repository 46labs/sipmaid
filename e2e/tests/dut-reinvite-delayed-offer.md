```mermaid
sequenceDiagram
  %% @name dut-reinvite-delayed-offer
  %% @description Bodyless re-INVITE through the DUT (RFC 3261 14.1, 13.2.1): the DUT forwards it bodyless, anchors the far end's offer in the 200 and the answer in the ACK, and media moves to the codec they agree on, from either end.
  %% @tags dut, signaling, media, reinvite, delayed-offer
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
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.sdp.codec contains PCMU
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% The re-INVITE carries no SDP, and the DUT must not add one.
  %% @timeout 5s
  %% @sdp.mode delayed
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.body.content equals

  %% The far end offers PCMA only in its 200. The DUT anchors it: the
  %% UAC sees an rtpengine port (30000-30099), not the UAS's own.
  %% @sdp.codec PCMA
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.sdp.codec contains PCMA
  %% @assert.sdp.codec absent PCMU
  %% @assert.body.content contains m=audio 300

  %% The answer rides the ACK, anchored the other way.
  UAC->>DUT: ACK
  DUT->>UAS: ACK
  %% @assert.sdp.codec contains PCMA
  %% @assert.body.content contains m=audio 300

  %% Audio both ways through rtpengine over the new session.
  %% @media sendrecv 3s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.verify both
  %% @assert.media both bidirectional
  %% @assert.media both rtp_codec=PCMA
  Note over UAC,UAS: RTP Media

  %% The other direction: the far end sends the bodyless re-INVITE, the
  %% UAC offers PCMU only in its 200 and the far end answers in the ACK.
  %% The DUT anchors both hops of that exchange too.
  %% @timeout 5s
  %% @sdp.mode delayed
  UAS->>DUT: INVITE
  DUT-->>UAS: 100 Trying
  DUT->>UAC: INVITE
  %% @assert.body.content equals
  %% @sdp.codec PCMU
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
  %% @assert.sdp.codec contains PCMU
  %% @assert.sdp.codec absent PCMA
  %% @assert.body.content contains m=audio 300
  UAS->>DUT: ACK
  DUT->>UAC: ACK
  %% @assert.sdp.codec contains PCMU
  %% @assert.body.content contains m=audio 300

  %% @media sendrecv 3s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.verify both
  %% @assert.media both bidirectional
  %% @assert.media both rtp_codec=PCMU
  Note over UAC,UAS: RTP Media

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
