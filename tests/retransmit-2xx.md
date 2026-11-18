```mermaid
sequenceDiagram
  %% @name retransmit-2xx
  %% @description A UAS repeats its 2xx while the ACK is held, on the RFC 3261 §13.3.1.4 schedule (T1, then 2*T1), and the UAC repeats its ACK: every copy is a line, as on the wire.
  %% @tags signaling, retransmit
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @retransmit delay=500ms
  UAS->>UAC: 200 OK
  %% @assert.header CSeq equals 1 INVITE
  %% @retransmit delay=1s
  UAS->>UAC: 200 OK
  %% @assert.copies 3
  UAC->>UAS: ACK
  %% @retransmit
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
