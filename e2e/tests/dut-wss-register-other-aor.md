```mermaid
sequenceDiagram
  %% @name dut-wss-register-other-aor
  %% @description Browser REGISTER over WSS for another user's address of record: valid credentials, refused with 403
  %% @tags dut, signaling, wss, register
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15064 transport=wss tls_insecure=true origin=https://portal.test domain=sipmaid-dut auth_user=alice auth_pass=secret
  %% @participant.DUT type=passthrough target=127.0.0.1:5063 transport=wss

  participant UAC
  participant DUT

  %% @timeout 5s
  %% @header From-User: bob
  %% @header To-User: bob
  UAC->>DUT: REGISTER
  DUT-->>UAC: 401 Unauthorized
  %% @header From-User: bob
  %% @header To-User: bob
  UAC->>DUT: REGISTER
  DUT-->>UAC: 403 Forbidden
```
