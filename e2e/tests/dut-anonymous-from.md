```mermaid
sequenceDiagram
  %% @name dut-anonymous-from
  %% @description DUT forwards an anonymous From, asserted identity and Privacy to the real target's Request-URI, and the BYE keeps the From
  %% @tags dut, signaling, identity
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: anonymous
  %% @header From-Host: anonymous.invalid
  %% @header From-Display: Anonymous
  %% @header To-User: +18005551234
  %% @header P-Asserted-Identity: <sip:+15551234567@carrier.example>
  %% @header Privacy: id
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.header From contains "Anonymous" <sip:anonymous@anonymous.invalid>
  %% @assert.ruri equals sip:+18005551234@127.0.0.1:15062
  %% @assert.header P-Asserted-Identity contains +15551234567@carrier.example
  %% @assert.header Privacy contains id
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  %% @assert.header From contains "Anonymous" <sip:anonymous@anonymous.invalid>
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
