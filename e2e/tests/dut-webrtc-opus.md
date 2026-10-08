```mermaid
sequenceDiagram
  %% @name dut-webrtc-opus
  %% @description An Opus-only browser offer over WebRTC: rtpengine transcodes to G.711 toward the plain UAS and back; the UAS hears the tone, the browser side receives Opus
  %% @tags dut, media, webrtc, opus
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15064 transport=wss tls_insecure=true origin=https://portal.test domain=sipmaid-dut auth_user=alice auth_pass=secret media=webrtc codec=opus
  %% @participant.DUT type=passthrough target=127.0.0.1:5063 transport=wss
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec opus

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
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.body contains PCMU/8000
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.body contains opus/48000
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 4s
  %% @media.play UAC=audio/tone-1khz.opus
  %% @media.play UAS=audio/tone-880.wav
  %% @media.verify both
  %% @assert.media UAC srtp=dtls
  %% @assert.media UAC codec=opus
  %% @assert.media UAS codec=PCMU
  %% @assert.media UAS bidirectional
  %% @assert.media UAC ssrc_stable
  Note over UAC,UAS: Opus in, G.711 out

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
