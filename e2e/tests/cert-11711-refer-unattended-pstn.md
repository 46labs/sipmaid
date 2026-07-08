```mermaid
sequenceDiagram
  %% @name cert-11711-refer-unattended-pstn
  %% @description Cert §11.7 11711 · P1 · Both · Auto A — Unattended (blind) transfer initiated by PSTN side. Library items #15 + #16: assert_allow_header_for_transfer_method (REFER absent from Allow on referee, NOTIFY present; REFER + NOTIFY + Replaces present on transferor) + assert_refer_size_handling (REFER body up to 400 symbols, ideally 1000+).
  %% @tags dut, cert, 11711, refer, transfer, unattended, library-15, library-16
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% v0.1.25: outbound-leg dispatch + cluster-3 REFER primitives.
  %% Simplified to single-call REFER/NOTIFY chain (transfer target
  %% is out-of-scope for the DUT probe — only the SIP signaling
  %% shape is asserted). Allow-header + Refer-To size assertions
  %% are separate cluster-3 followup gaps.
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
  Note over UAC,UAS: Connected

  %% PSTN (UAS) initiates REFER to a transfer target
  %% @header Refer-To: <sip:+15551239999@example.com>
  UAS->>DUT: REFER
  DUT->>UAC: REFER
  UAC->>DUT: 202 Accepted
  DUT->>UAS: 202 Accepted

  %% NOTIFY sipfrag 100 → 200 sequence
  UAC->>DUT: NOTIFY
  DUT->>UAS: NOTIFY
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: NOTIFY
  DUT->>UAS: NOTIFY
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK

  %% Original call torn down post-transfer
  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
