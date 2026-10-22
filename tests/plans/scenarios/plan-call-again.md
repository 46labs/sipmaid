```mermaid
sequenceDiagram
  %% @name plan-call-again
  %% @description Call from an included plan
  %% @tags plan
  %% @timeout 10s
  %% @participant.UAC bind={uac} transport=udp
  %% @participant.UAS bind={uas} transport=udp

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
