```mermaid
sequenceDiagram
  %% @name cert-11550-bye-pstn-outbound-connected
  %% @description Cert §11.5 11550 · P1 · Both · Auto C — PSTN disconnects outbound connected call.
  %% @tags dut, cert, 11550, bye
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% v0.1.25: outbound-leg dispatch landed. Outbound direction of 11530.
  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAS->>DUT: INVITE
  DUT-->>UAS: 100 Trying
  DUT->>UAC: INVITE
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
  UAS->>DUT: ACK
  DUT->>UAC: ACK

  %% @media sendrecv 3s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media both bidirectional
  Note over UAC,UAS: Connected outbound

  %% PSTN (UAS) disconnects
  UAS->>DUT: BYE
  DUT->>UAC: BYE
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
```
