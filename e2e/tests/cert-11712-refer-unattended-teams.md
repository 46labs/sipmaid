```mermaid
sequenceDiagram
  %% @name cert-11712-refer-unattended-teams
  %% @description Cert §11.7 11712 · P1 · Both · Auto A — Unattended transfer initiated by Teams side.
  %% @tags dut, cert, 11712, refer, transfer, unattended
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% v0.1.25: sibling of green cert-11711; Teams (UAC) is the referrer.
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

  %% @header Refer-To: <sip:+18005554321@example.com>
  UAC->>DUT: REFER
  DUT->>UAS: REFER
  UAS->>DUT: 202 Accepted
  DUT->>UAC: 202 Accepted

  UAS->>DUT: NOTIFY
  DUT->>UAC: NOTIFY
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
  UAS->>DUT: NOTIFY
  DUT->>UAC: NOTIFY
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK

  UAS->>DUT: BYE
  DUT->>UAC: BYE
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
```
