```mermaid
sequenceDiagram
  %% @name late-fork-2xx-teardown
  %% @description A forked 2xx left up when the scenario ends: the runner ends both answered branches, the one the scenario did not (RFC 3261 §13.2.2.4)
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
```
