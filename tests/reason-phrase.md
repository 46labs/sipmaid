```mermaid
sequenceDiagram
  %% @name reason-phrase
  %% @description A response's reason phrase is asserted at the receiver and the sender
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying
  %% @assert.reason equals Trying
  UAS->>UAC: 603 Network Blocked
  %% @assert.reason equals Network Blocked
  %% @assert.reason contains Blocked
  %% @assert.reason format ^Network [A-Z][a-z]+$
  UAC->>UAS: ACK
```
