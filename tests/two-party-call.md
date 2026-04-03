```mermaid
sequenceDiagram
  %% @name two-party-call
  %% @description Simple two-party INVITE/200/ACK/BYE
  %% @tags smoke, signaling
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
