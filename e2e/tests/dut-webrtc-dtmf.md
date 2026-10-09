```mermaid
sequenceDiagram
  %% @name dut-webrtc-dtmf
  %% @description RFC 4733 digits from the browser side over WebRTC (SRTP) reach the plain UAS as telephone-events through rtpengine; audio is a different tone per side
  %% @tags dut, media, webrtc, dtmf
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
  DUT-->>UAC: 407 Proxy Authentication Required
  UAC->>DUT: ACK
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.body contains telephone-event/8000
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 4s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.dtmf UAC=1234*#
  %% @media.verify both
  %% @assert.media UAC srtp=dtls
  %% @assert.media UAS dtmf=1234*#
  %% @assert.media UAS dtmf_telephone_event
  %% @assert.media both bidirectional
  Note over UAC,UAS: Tones each way, then digits

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
