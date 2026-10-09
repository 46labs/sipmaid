```mermaid
sequenceDiagram
  %% @name dut-wss-register
  %% @description Browser REGISTER over WSS: challenged with 401, answered with digest credentials, accepted
  %% @tags dut, signaling, wss, register
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15064 transport=wss tls_insecure=true origin=https://portal.test domain=sipmaid-dut auth_user=alice auth_pass=secret
  %% @participant.DUT type=passthrough target=127.0.0.1:5063 transport=wss

  participant UAC
  participant DUT

  %% @timeout 5s
  %% @header Expires: 120
  UAC->>DUT: REGISTER
  DUT-->>UAC: 401 Unauthorized
  %% @assert.header WWW-Authenticate contains realm="sipmaid-dut"
  %% @header Expires: 120
  UAC->>DUT: REGISTER
  DUT-->>UAC: 200 OK
  %% @assert.header Contact contains transport=ws
  %% @assert.header Contact contains expires=120
```
