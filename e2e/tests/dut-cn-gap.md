```mermaid
sequenceDiagram
  %% @name dut-cn-gap
  %% @description The UAS is silent and only sends CN (send_cn on it alone) while the UAC plays a tone through rtpengine: the UAC receives CN with no gap over 150ms, since CN counts, and the UAS receives the tone with no gap over 200ms.
  %% @tags dut, media, cn, rtp
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp cn=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp cn=true send_cn=true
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
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% CN goes out every 100 ms, so a 150 ms bound holds only if every one
  %% crosses the DUT.
  %% @media sendrecv 1.5s
  %% @media.play UAC=audio/reference.wav
  %% @assert.media UAC cn_present
  %% @assert.media UAC rtp_max_gap=150ms
  %% @assert.media UAS rtp_max_gap=200ms
  %% @assert.media UAS cn_generated
  Note over UAC,UAS: Tone one way, CN the other

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
