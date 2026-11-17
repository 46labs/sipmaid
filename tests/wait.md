```mermaid
sequenceDiagram
  %% @name wait
  %% @description @wait holds the step below it with no call up, after its actions
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @dialog first
  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK
  UAC->>UAS: BYE
  UAS->>UAC: 200 OK

  %% Idle, no call up.
  %% @dialog second
  %% @wait 300ms
  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK
  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
