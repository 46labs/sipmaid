```mermaid
sequenceDiagram
  %% @name dut-rtcp-silent-trunk
  %% @description The trunk sends no RTCP (rtcp=off). This DUT relays RTCP and generates none, so the Teams side gets none while the trunk still gets the Teams side's. A DUT that generates RTCP for a silent trunk (cert 11367) shows rtcp_present on UAC instead.
  %% @tags dut, media, rtcp
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp rtcp=off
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

  %% @media sendrecv 6s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.playCount 4
  %% @assert.media UAC rtcp_absent
  %% @assert.media UAS rtcp_present
  %% @assert.media both bidirectional
  Note over UAC,UAS: The trunk stays silent on RTCP

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
