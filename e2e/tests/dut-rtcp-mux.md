```mermaid
sequenceDiagram
  %% @name dut-rtcp-mux
  %% @description Both legs run rtcp_mux=true through rtpengine: the UAC's offer and the UAS's answer carry a=rtcp-mux, rtpengine keeps it on each leg, and rtcp_mux proves RTCP arrived on each side's RTP port. diago reports RTCP every 5s, so the 2s reference plays three times.
  %% @tags dut, media, rtcp-mux
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp rtcp_mux=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp rtcp_mux=true
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.sdp.rtcp-mux present
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.sdp.rtcp-mux present
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 6s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.playCount 3
  %% @assert.media both rtcp_mux
  %% @assert.media both rtp_codec=PCMU
  Note over UAC,UAS: RTP and RTCP on one port per leg

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
