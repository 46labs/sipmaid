```mermaid
sequenceDiagram
  %% @name dut-wss-invite-auth
  %% @description Browser INVITE over WSS: unauthenticated INVITE is challenged, the authenticated one reaches the UAS with the entered caller ID and without the forged P-Asserted-Identity, REFER is refused, BYE ends both legs
  %% @tags dut, signaling, wss
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15064 transport=wss tls_insecure=true origin=https://portal.test domain=sipmaid-dut auth_user=alice auth_pass=secret
  %% @participant.DUT type=passthrough target=127.0.0.1:5063 transport=wss
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  %% @header P-Asserted-Identity: <sip:+12125550000@evil.example>
  UAC->>DUT: INVITE
  DUT-->>UAC: 407 Proxy Authentication Required
  UAC->>DUT: ACK
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  %% @header P-Asserted-Identity: <sip:+12125550000@evil.example>
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.header From contains +15551234567
  %% @assert.header P-Asserted-Identity absent
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @header Refer-To: <sip:+19995550000@sipmaid-dut>
  UAC->>DUT: REFER
  DUT-->>UAC: 403 Forbidden

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
