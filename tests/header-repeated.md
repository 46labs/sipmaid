```mermaid
sequenceDiagram
  %% @name header-repeated
  %% @description Repeated header values combine in order and count; names match in any case
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  %% @header Record-Route: <sip:127.0.0.1:15062;lr;hop=1>, <sip:127.0.0.1:15062;lr;hop=2>
  %% @header History-Info: <sip:a@example.com>;index=1, "Doe, J" <sip:b@example.com>;index=1.1
  %% @header x-ms-sbc: 46labs/PEE/1.0
  UAC->>UAS: INVITE
  %% @assert.header Record-Route count 2
  %% @assert.header History-Info count 2
  %% @assert.header X-MS-SBC equals 46labs/PEE/1.0
  %% @assert.header Diversion count 0
  UAS-->>UAC: 100 Trying
  UAS->>UAC: 200 OK
  %% @assert.header Record-Route equals <sip:127.0.0.1:15062;lr;hop=1>, <sip:127.0.0.1:15062;lr;hop=2>
  %% @assert.header record-route count 2
  %% @assert.header Via count 1
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
