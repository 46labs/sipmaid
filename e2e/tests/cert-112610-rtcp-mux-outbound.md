```mermaid
sequenceDiagram
  %% @name cert-112610-rtcp-mux-outbound
  %% @description Cert §11.3 112610 · P2 · Both · Auto A/B — Outbound RTCP-mux: UAS-originated offer carries `a=rtcp-mux`; UAC answer (via DUT) echoes it. Scope is SDP-echo only (`rtcp_mux_negotiated` check). Sister to 11369 (inbound). Wire-side mux honoring deferred (see 11369 note).
  %% @tags dut, cert, 112610, rtcp-mux, library-11
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% v0.1.25: outbound-leg dispatch landed in opensips.cfg — DUT now
  %% routes UAS-originated +1<num> INVITEs back to UAC:15060 by
  %% source-port discrimination ($sp == 15062 → :15060).
  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  %% @sdp.rtcp-mux true
  UAS->>DUT: INVITE
  DUT-->>UAS: 100 Trying
  DUT->>UAC: INVITE
  %% @assert.sdp.rtcp-mux present
  %% @sdp.rtcp-mux true
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
  %% @assert.sdp.rtcp-mux present
  UAS->>DUT: ACK
  DUT->>UAC: ACK

  %% @media sendrecv 3s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media UAC rtcp_mux_negotiated
  %% @assert.media UAS rtcp_mux_negotiated
  %% @assert.media both bidirectional
  Note over UAC,UAS: Outbound rtcp-mux

  UAS->>DUT: BYE
  DUT->>UAC: BYE
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
```
