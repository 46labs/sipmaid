```mermaid
sequenceDiagram
  %% @name header-excludes
  %% @description excludes checks a token is not among a header's values, parameters dropped
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  %% @header Supported: timer, 199
  %% @header Allow-Events: talk, hold;x=1
  UAC->>UAS: INVITE
  %% @assert.header Supported excludes 100rel
  %% @assert.header Allow-Events excludes refer
  %% @assert.header X-Missing excludes refer
  UAS-->>UAC: 100 Trying
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
