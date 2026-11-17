```mermaid
sequenceDiagram
  %% @name header-replace
  %% @description A @header naming a header the endpoint sets replaces it (Max-Forwards: 0 goes alone); a list header adds to the endpoint's
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  %% @header Max-Forwards: 0
  UAC->>UAS: OPTIONS
  %% @assert.header Max-Forwards equals 0
  %% @assert.header Max-Forwards count 1
  UAS->>UAC: 200 OK

  %% @timeout 5s
  %% @header Max-Forwards: 0
  %% @header Allow: INFO
  UAC->>UAS: INVITE
  %% @assert.header Max-Forwards equals 0
  %% @assert.header Allow contains INFO
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
