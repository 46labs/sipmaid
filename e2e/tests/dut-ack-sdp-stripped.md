```mermaid
sequenceDiagram
  %% @name dut-ack-sdp-stripped
  %% @description SDP in an ACK whose 2xx carried no offer answers nothing (RFC 3261 13.2.1, RFC 3264 4): the DUT strips it, as PEE #1007 does, and the far end gets a bodyless ACK.
  %% @tags dut, signaling, delayed-offer
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  %% An early-offer call: the INVITE offers, the 200 answers.
  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK

  %% @body.type application/sdp
  %% @body.file tests/fixtures/update-offer.sdp
  UAC->>DUT: ACK
  DUT->>UAS: ACK
  %% @assert.body.content equals

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
