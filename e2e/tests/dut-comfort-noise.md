```mermaid
sequenceDiagram
  %% @name dut-comfort-noise
  %% @description UAC with SendCN=true emits RFC 3389 Comfort Noise during silence; cn_generated latches on UAC's Stats. Receive-side cn_present on UAS is NOT asserted because diago v0.28.0 drops inbound PT 13 unless CN is in the negotiated codec list (cluster-5 #5 carry-over to a future codec-edges sub-cycle).
  %% @tags dut, media, cn, cluster-5
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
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

  %% Pure-silence window: no @media.play on either side. UAC's CN
  %% goroutine ticks every 100ms during the 3s window and emits PT 13
  %% packets, which OnRTPWrite latches as Stats.CNSent → cn_generated
  %% passes.
  %%
  %% NOTE: rtpengine default config may strip or transcode PT 13.
  %% TODO if this test fails post-run: confirm rtpengine.conf passes
  %% CN through (rtcp-mux + codec policy); otherwise the CN packets
  %% UAC emits won't even leave UAC's local socket if SRTP rewrite
  %% intercepts them. For this scenario (no SRTP) that's unlikely
  %% but worth verifying.
  %% @media sendrecv 3s
  %% @assert.media UAC cn_generated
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
