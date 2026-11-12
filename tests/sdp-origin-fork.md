```mermaid
sequenceDiagram
  %% @name sdp-origin-fork
  %% @description Each early dialog keeps its own o= version: branch a's 200 repeats its 183 after branch b sent a different 183 (RFC 3264 §8)
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying
  %% @sdp.preview
  UAS-->>UAC: 183 Session Progress
  %% @branch a
  %% @sdp.preview
  %% @sdp.direction inactive
  UAS-->>UAC: 183 Session Progress
  %% @branch b
  UAS->>UAC: 200 OK
  %% @branch a
  %% The origin check compares with the last SDP of either branch, so the
  %% golden pins the versions: branch a's 200 carries its 183's.
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
