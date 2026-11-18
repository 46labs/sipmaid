```mermaid
sequenceDiagram
  %% @name late-fork-2xx
  %% @description A second 2xx to one INVITE on another branch, after the first was acknowledged: the UAC acknowledges it and ends that dialog (RFC 3261 §13.2.2.4, RFC 6026)
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @branch a
  UAC->>UAS: ACK
  %% @branch a
  UAS->>UAC: 200 OK
  %% @branch b
  UAC->>UAS: ACK
  %% @branch b
  UAC->>UAS: BYE
  %% @branch b
  UAS->>UAC: 200 OK
  %% @branch b
  UAC->>UAS: BYE
  %% @branch a
  UAS->>UAC: 200 OK
  %% @branch a
```
