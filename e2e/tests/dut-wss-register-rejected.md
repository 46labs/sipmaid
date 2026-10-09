```mermaid
sequenceDiagram
  %% @name dut-wss-register-rejected
  %% @description Browser REGISTER over WSS with a wrong password: challenged, answered, challenged again
  %% @tags dut, signaling, wss, register
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15064 transport=wss tls_insecure=true origin=https://portal.test domain=sipmaid-dut auth_user=alice auth_pass=wrong
  %% @participant.DUT type=passthrough target=127.0.0.1:5063 transport=wss

  participant UAC
  participant DUT

  %% @timeout 5s
  UAC->>DUT: REGISTER
  DUT-->>UAC: 401 Unauthorized
  UAC->>DUT: REGISTER
  DUT-->>UAC: 401 Unauthorized
```
