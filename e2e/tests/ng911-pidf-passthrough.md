```mermaid
sequenceDiagram
  %% @name ng911-pidf-passthrough
  %% @description NG911 location conveyance: a multipart SDP + PIDF-LO INVITE survives the DUT intact (RFC 6442). TLS because the body exceeds UDP MTU (RFC 3261 18.1.1).
  %% @tags dut, ng911, multipart, tls
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.PSAP bind=127.0.0.1:15063 transport=tls tls_insecure=true

  participant UAC
  participant DUT
  participant PSAP

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  %% @header Geolocation: <cid:target123@atlanta.example.com>;inserted-by=endpoint
  %% @header Geolocation-Routing: yes
  %% @body.part application/sdp generated
  %% @body.part application/pidf+xml file=e2e/fixtures/pidf-lo.xml cid=target123@atlanta.example.com disposition=by-reference;handling=optional
  UAC->>DUT: INVITE

  DUT-->>UAC: 100 Trying

  DUT->>PSAP: INVITE
  %% @assert.body.type equals multipart/mixed
  %% @assert.body.parts count 2
  %% @assert.body.part application/sdp count 1
  %% @assert.body.part application/pidf+xml count 1
  %% @assert.body.part application/pidf+xml contains civicAddress
  %% @assert.body.part application/pidf+xml contains 1600
  %% @assert.body.part application/pidf+xml header Content-ID equals target123@atlanta.example.com
  %% @assert.body.part application/pidf+xml header Content-Disposition contains by-reference
  %% @assert.header Geolocation contains cid:target123@atlanta.example.com
  %% @assert.header Geolocation-Routing equals yes
  %% @assert.sdp.direction sendrecv

  PSAP->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>PSAP: ACK

  UAC->>DUT: BYE
  DUT->>PSAP: BYE
  PSAP->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
