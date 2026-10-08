```mermaid
sequenceDiagram
  %% @name dut-webrtc-media-udp
  %% @description WebRTC media (ICE, DTLS-SRTP, rtcp-mux) from the UAC over UDP signaling; rtpengine terminates it toward a plain RTP UAS; audio both ways
  %% @tags dut, media, webrtc
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp media=webrtc
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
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
  %% @assert.body contains RTP/AVP 0
  %% @assert.body absent a=fingerprint
  %% @assert.body absent a=ice-ufrag
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.body contains UDP/TLS/RTP/SAVPF
  %% @assert.body contains a=fingerprint
  %% @assert.body contains a=rtcp-mux
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 3s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media UAC srtp=dtls
  %% @assert.media UAC ice=connected
  %% @assert.media UAS rtp=plain
  %% @assert.media UAS ssrc_stable
  %% @assert.media UAC ssrc_stable
  %% @assert.media both bidirectional
  Note over UAC,UAS: WebRTC media

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
