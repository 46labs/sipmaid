```mermaid
sequenceDiagram
  %% @name reinvite-retransmit
  %% @description An exact copy of a re-INVITE (same Via branch, CSeq and body) sent 1ms after it: the far end's transaction absorbs it and answers once.
  %% @tags signaling, reinvite, retransmit
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% Nothing sits between the two, so both reach the UAS.
  UAC->>UAS: INVITE
  %% @retransmit delay=1ms
  UAC->>UAS: INVITE
  %% @assert.copies 2
  UAS->>UAC: 200 OK
  %% @assert.header CSeq equals 2 INVITE
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
