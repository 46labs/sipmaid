```mermaid
sequenceDiagram
  %% @name dut-ice-plain
  %% @description ice=true on both legs of a plain RTP call through rtpengine: each side gets ICE credentials and candidates in the description it receives, ICE connects, and audio flows both ways
  %% @tags dut, media, ice
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp ice=true rtcp_mux=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp ice=true rtcp_mux=true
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
  %% @assert.sdp.ice-ufrag present
  %% @assert.sdp.candidate present
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  %% @assert.sdp.ice-ufrag present
  %% @assert.sdp.candidate present
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media UAC ice=connected
  %% @assert.media UAS ice=connected
  %% @assert.media both bidirectional
  Note over UAC,UAS: RTP over ICE through rtpengine

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
