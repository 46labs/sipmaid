```mermaid
sequenceDiagram
  %% @name tls-long-dialog
  %% @description Holds a TLS dialog idle for 5 minutes with no SIP or RTP traffic, then requires the BYE to still go through. Models a long Teams call over a trunk the proxy may recycle underneath us.
  %% @tags dut, long, tls
  %% @timeout 7m
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls tls_insecure=true

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 10s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  %% @assert.tls.version range >=1.2
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 5m
  Note over UAC,UAS: idle 5m — no RTP, no SIP, connection untouched

  %% @timeout 10s
  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
