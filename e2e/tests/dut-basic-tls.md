```mermaid
sequenceDiagram
  %% @name dut-basic-tls
  %% @description Basic call through DUT over TLS, asserts handshake TLS version on the UAC→DUT leg
  %% @tags dut, signaling, tls
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls tls_insecure=true

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  %% @assert.tls.version range >=1.2
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.tls.cert_names contains sipmaid-dut
  %% @assert.tls.cert_valid_for equals sipmaid-dut
  UAS->>DUT: 200 OK
  %% @assert.tls.cert_names contains sipmaid-dut
  DUT->>UAC: 200 OK
  %% @assert.tls.cert_names contains sipmaid-dut
  %% @assert.tls.cert_valid_for equals sipmaid-dut
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
