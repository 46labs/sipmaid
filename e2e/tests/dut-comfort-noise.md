```mermaid
sequenceDiagram
  %% @name dut-comfort-noise
  %% @description UAC and UAS negotiate CN (cn=true); UAC emits RFC 3389 Comfort Noise during silence and UAS receives it through the DUT.
  %% @tags dut, media, cn, cluster-5
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp cn=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp cn=true
  %% @media.codec PCMU
  %% @media.send_cn true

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

  %% Pure-silence window: both sides send CN every 100 ms.
  %% @media sendrecv 3s
  %% @assert.media UAC cn_generated
  %% @assert.media UAS cn_present
  Note over UAC,UAS: Silence window — UAC emits CN

  %% CN keeps its clock while the playback holds the send lock, so the
  %% DUT relays it continuous with arrival (RFC 3550 §5.1).
  %% @media sendrecv 2s
  %% @media.play UAC=audio/reference.wav
  %% @assert.media UAS rtp_continuous
  Note over UAC,UAS: Playback between CN

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
