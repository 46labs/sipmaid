```mermaid
sequenceDiagram
  %% @name dut-webrtc-video
  %% @description A browser offer with a bundled receive-only video section beside the audio: the DUT carries it to the UAS, the UAS declines it with port 0, the answer back to the browser keeps the declined section, and audio flows both ways
  %% @tags dut, media, webrtc, wss, video
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15064 transport=wss tls_insecure=true origin=https://portal.test domain=sipmaid-dut auth_user=alice auth_pass=secret media=webrtc video=recvonly
  %% @participant.DUT type=passthrough target=127.0.0.1:5063 transport=wss
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 407 Proxy Authentication Required
  UAC->>DUT: ACK
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  %% @assert.sdp.video present
  %% @assert.body contains a=group:BUNDLE 0 1
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.sdp.video present
  %% @assert.body contains RTP/AVP 0
  %% @assert.body absent a=fingerprint
  UAS->>DUT: 200 OK
  %% @assert.sdp.video declined
  %% @assert.sdp.direction sendrecv
  DUT->>UAC: 200 OK
  %% @assert.sdp.video declined
  %% @assert.body contains UDP/TLS/RTP/SAVPF
  %% @assert.body contains a=rtcp-mux
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 3s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.verify both
  %% @assert.media UAC srtp=dtls
  %% @assert.media UAC ice=connected
  %% @assert.media UAS rtp=plain
  %% @assert.media both bidirectional
  Note over UAC,UAS: Audio beside the declined video

  UAS->>DUT: BYE
  DUT->>UAC: BYE
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
```
