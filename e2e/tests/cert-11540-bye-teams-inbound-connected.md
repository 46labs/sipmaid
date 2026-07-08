```mermaid
sequenceDiagram
  %% @name cert-11540-bye-teams-inbound-connected
  %% @description Cert §11.5 11540 · P1 · Both · Auto C — Teams disconnects inbound connected call. Clean BYE.
  %% @tags dut, cert, 11540, bye
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% v0.1.25: sibling of 11530; Teams (UAC) is the disconnecting party.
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

  %% @media sendrecv 3s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media both bidirectional
  Note over UAC,UAS: Connected

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
