```mermaid
sequenceDiagram
  %% @name cert-11369-rtcp-mux-inbound
  %% @description Cert §11.3 11369 · P2 · Both · Auto A/B — Inbound RTCP-mux: UAC-originated offer carries `a=rtcp-mux`; UAS answer (via DUT) echoes it. Scope is SDP-echo only (`rtcp_mux_negotiated` check, v0.1.24 semantics). Wire-side mux honoring — RTCP actually flowing on the RTP port — is NOT asserted (diago v0.28.0 drops RTCP on RTP socket; deferred to libpcap-live sniffer). Library item #11 `assert_rtcp_mux`. Sister cell to 112610 (outbound).
  %% @tags dut, cert, 11369, rtcp-mux, library-11
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% v0.1.24: sticky-SDP-mux fix landed; rtcp_mux_negotiated now
  %% reads LocalNegotiatedSDP / RemoteNegotiatedSDP which are
  %% latched at the O/A body time and survive ACK. Full wire-side
  %% mux validation (RTCP arriving on the RTP port specifically)
  %% still requires libpcap-live raw-socket sniffing — deferred.
  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  %% @sdp.rtcp-mux true
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.sdp.rtcp-mux present
  %% @sdp.rtcp-mux true
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.sdp.rtcp-mux present
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 3s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media UAC rtcp_mux_negotiated
  %% @assert.media UAS rtcp_mux_negotiated
  %% @assert.media both bidirectional
  Note over UAC,UAS: Inbound rtcp-mux

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
