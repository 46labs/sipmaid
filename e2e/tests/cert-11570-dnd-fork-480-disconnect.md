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

  %% PENDING: needs (a) cluster-3 forking primitives for the N
  %% provisional ringers; (b) ability to emit a 480 from one fork
  %% branch after early media — sipmaid supports per-branch
  %% responses via @branch annotation; (c) cluster-3 multi-branch
  %% disposition test pattern.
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
