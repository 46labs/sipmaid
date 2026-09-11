```mermaid
sequenceDiagram
  %% @name dut-advertise-wildcard-bind
  %% @description Wildcard bind with advertise_sip/advertise_media — SIP and RTP reach a wildcard-bound endpoint that advertises a routable address
  %% @tags dut, media, advertise
  %% @timeout 30s
  %% @participant.UAC bind=0.0.0.0:15060 advertise_sip=127.0.0.1:15060 advertise_media=127.0.0.1 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=0.0.0.0:15062 advertise_sip=127.0.0.1:15062 advertise_media=127.0.0.1 transport=udp
  %% @media.codec PCMU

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
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% Media proves the advertised address is the one that works: the RTP
  %% sockets bound 0.0.0.0, and rtpengine only ever learned 127.0.0.1 from
  %% the SDP this endpoint advertised.
  %% @media sendrecv 3s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media both bidirectional
  Note over UAC,UAS: RTP Media

  %% In-dialog routing proves the advertised Contact is reachable: the DUT
  %% addresses this BYE to the Contact the UAS advertised, not to its bind.
  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
