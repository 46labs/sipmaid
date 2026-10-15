```mermaid
sequenceDiagram
  %% @name require-100rel
  %% @description INVITE with Require: 100rel to a UAS without 100rel (RFC 3261 8.2.2.3): 420 Bad Extension with Unsupported: 100rel.
  %% @tags signaling, 100rel
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  %% @header Supported: 100rel
  %% @header Require: 100rel
  UAC->>UAS: INVITE
  %% @header Unsupported: 100rel
  UAS->>UAC: 420 Bad Extension
  %% @assert.header Unsupported contains 100rel
  UAC->>UAS: ACK
```
