```mermaid
sequenceDiagram
  %% @name cert-11443-cn-mute-3min-inbound
  %% @description Cert §11.4 11443 · P1 · Both · Auto B — Inbound 3-min mute. Direction-flipped sister to 11442.
  %% @tags dut, cert, 11443, cn, mute, library-14
  %% @timeout 240s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU
  %% @media.send_cn true

  participant UAC
  participant DUT
  participant UAS

  %% COVERAGE: the 3-minute CN-mute inbound flow passes. Lives in the long lane
  %% (3m runtime, too slow for the per-commit suite). The outbound twin,
  %% cert-11442, is still pending — see its own note.
  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 180s
  %% @assert.media UAS cn_generated
  %% @assert.media UAC cn_generated
  Note over UAC,UAS: 3-min mute inbound, CN both ways

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
