```mermaid
sequenceDiagram
  %% @name basic-call
  %% @description Basic INVITE/200/ACK/BYE flow
  %% @tags smoke
  %% @timeout 30s
  %% @participant.UAC bind=0.0.0.0:5060 transport=udp
  %% @participant.UAS bind=0.0.0.0:5062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
