```mermaid
sequenceDiagram
  %% @name dut-topology-hiding
  %% @description Verify DUT strips UAC topology before forwarding to UAS
  %% @tags dut, signaling, topology-hiding
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @assert.every requests header Via count 1
  %% @assert.every responses header Record-Route count 0
  %% @assert.every requests,responses header Contact[*].hosttype equals ipv4

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.header Via contains :5060
  %% @assert.header Via count 1
  %% @assert.header Record-Route count 0
  %% @assert.header Contact contains did=
  %% @assert.header Contact.uriparam.did present
  %% @assert.header Contact[*].hosttype equals ipv4
  %% @assert.header Via.port equals 5060
  %% @assert.header Via.param.branch format ^z9hG4bK
  %% @assert.header Call-ID matches SIPMAID_*
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.header Via count 1
  %% @assert.header Record-Route count 0
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
