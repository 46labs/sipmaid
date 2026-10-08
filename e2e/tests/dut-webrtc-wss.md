```mermaid
sequenceDiagram
  %% @name dut-webrtc-wss
  %% @description The browser path end to end: WSS with Origin, digest on the INVITE, WebRTC media (ICE, DTLS-SRTP, rtcp-mux) terminated by rtpengine toward a plain UAS, audio both ways, BYE from the far end back over the WebSocket
  %% @tags dut, media, webrtc, wss
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15064 transport=wss tls_insecure=true origin=https://portal.test domain=sipmaid-dut auth_user=alice auth_pass=secret media=webrtc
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
  %% @assert.tls.version range >=1.2
  DUT-->>UAC: 407 Proxy Authentication Required
  UAC->>DUT: ACK
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.header From contains +15551234567
  %% @assert.body contains RTP/AVP 0
  %% @assert.body absent a=fingerprint
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.body contains UDP/TLS/RTP/SAVPF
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
  %% @assert.media both bidirectional
  Note over UAC,UAS: Browser media

  UAS->>DUT: BYE
  DUT->>UAC: BYE
  UAC->>DUT: 200 OK
  DUT->>UAS: 200 OK
```
