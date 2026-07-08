```mermaid
sequenceDiagram
  %% @name dut-rtcp-mux
  %% @description UAC offers a=rtcp-mux in INVITE SDP; DUT (rtpengine) and UAS echo it in 200 OK; rtcp_mux_negotiated passes via the cluster-5 #7 SDP-echo smoke check. Wire-side mux honoring (RTCP arriving on the RTP port) is NOT asserted — diago v0.28.0 has no mux support, so any RTCP that arrives on UAS's RTP socket is dropped before observation. The full wire-side validation is deferred to a future cluster-5 cycle (libpcap-live raw-socket sniffer or diago upgrade).
  %% @tags dut, media, rtcp-mux, cluster-5
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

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

  %% v0.1.24: rtcp_mux_negotiated is pure SDP-echo semantics —
  %% passes when the local offer had `a=rtcp-mux` AND the remote
  %% answer echoed it. The pre-fix third clause (`rtcp_recv > 0`)
  %% was dropped; RTCP presence is now decoupled from mux echo.
  %% Wire-side mux honoring (RTCP actually arriving on the RTP
  %% port) is still deferred — diago v0.28.0 drops RTCP on the RTP
  %% socket, so verification would need libpcap-live sniffing.
  %% @media sendrecv 3s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media UAC rtcp_mux_negotiated
  %% @assert.media UAS rtcp_mux_negotiated
  %% @assert.media both bidirectional
  Note over UAC,UAS: RTP+RTCP with mux negotiated

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
