```mermaid
sequenceDiagram
  %% @name cert-11570-dnd-fork-480-disconnect
  %% @description Cert §11.5 11570 · P1 · Both · Auto C — Disconnect call forked to "Do not Disturb" users. Proxy forks 180×N, sends local 183+SDP, then 480 Temporarily Unavailable; assert SBC processes 480 and disconnects; handles multiple replies.
  %% @tags dut, cert, 11570, dnd, forking, 480
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% COVERAGE: the DND fork flow (180 / 183 early media / 480 / ACK) passes end
  %% to end. This scenario carries NO assertions yet, so it proves the message
  %% sequence and nothing about content — the cell still wants per-branch
  %% disposition assertions. Green means the flow works, not that it is covered.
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
