```mermaid
sequenceDiagram
  %% @name dut-wss-register-wrong-header
  %% @description Browser REGISTER over WSS carrying Proxy-Authorization instead of Authorization is refused with 400
  %% @tags dut, signaling, wss, register
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15064 transport=wss tls_insecure=true origin=https://portal.test domain=sipmaid-dut auth_user=alice auth_pass=secret
  %% @participant.DUT type=passthrough target=127.0.0.1:5063 transport=wss

  participant UAC
  participant DUT

  %% @timeout 5s
  %% @header Proxy-Authorization: Digest username="x", realm="x", nonce="x", uri="x", response="x"
  UAC->>DUT: REGISTER
  DUT-->>UAC: 400 Bad Request
```
