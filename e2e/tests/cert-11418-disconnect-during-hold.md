```mermaid
sequenceDiagram
  %% @name cert-11418-disconnect-during-hold
  %% @description Cert §11.4 11418 · P1 · Both · Auto C — Inbound (and outbound variant — spec drafts both as one cell) call put on hold by Teams; PSTN side disconnects during hold. Assert call tears down cleanly; UX "no missed-call toast" → live/manual.
  %% @tags dut, cert, 11418, hold, disconnect, fsm
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls srtp=sdes tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls srtp=sdes tls_insecure=true
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% v0.1.26: shape-only cert cell — the SIP flow (INVITE, hold
  %% re-INVITE, BYE-during-hold, teardown) is the actual assertion.
  %% Explicit FSM PhaseHeld → PhaseTerminating transition assertion
  %% is a cluster-1 followup; UX no-toast is manual/live.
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

  %% Hold by Teams (UAC) — opensips auto-emits 100 Trying for the re-INVITE
  %% just like the initial INVITE, so the step must be listed for audit.
  %% @sdp.direction inactive
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 1s
  Note over UAC,UAS: Held

  %% PSTN-side (UAS) disconnects during hold
  UAS->>DUT: BYE
  DUT->>UAC: BYE
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
```
