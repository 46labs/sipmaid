```mermaid
sequenceDiagram
  %% @name plan-call-ringing
  %% @description Ringing call on the plan's provisioned binds
  %% @tags plan
  %% @timeout 10s
  %% @participant.UAC bind={uac} transport=udp
  %% @participant.UAS bind={uas} transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying
  UAS->>UAC: 180 Ringing
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
