```mermaid
sequenceDiagram
  %% @name dut-fork-480-disconnect
  %% @description Forked INVITE where every branch declines: 180 x N, local 183 + SDP early media, then 480 Temporarily Unavailable. Asserts sipmaid handles multiple replies and disconnects on the 480.
  %% @tags dut, dnd, forking, 480
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 180 Ringing
  DUT-->>UAC: 180 Ringing
  UAS->>DUT: 183 Session Progress
  DUT-->>UAC: 183 Session Progress
  UAS->>DUT: 480 Temporarily Unavailable
  DUT-->>UAC: 480 Temporarily Unavailable
  UAC->>DUT: ACK
  DUT->>UAS: ACK
```
