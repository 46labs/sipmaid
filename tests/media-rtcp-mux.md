```mermaid
sequenceDiagram
  %% @name media-rtcp-mux
  %% @description Both sides run rtcp_mux=true: the offer and answer carry a=rtcp-mux, as do a re-INVITE's and a bodyless re-INVITE's, and rtcp_mux proves each side's RTCP arrived on the other's RTP port, rtcp_present that diago read it; rtp_codec proves RTP still reaches diago through the demux. diago reports RTCP every 5s, so the 1.5s tones play four times.
  %% @tags media, rtcp-mux
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp rtcp_mux=true
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp rtcp_mux=true

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.sdp.rtcp-mux present
  UAC->>UAS: ACK

  %% @media sendrecv 6s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.playCount 4
  %% @assert.media both rtcp_mux
  %% @assert.media both rtcp_present
  %% @assert.media both rtp_codec=PCMU
  Note over UAC,UAS: RTP and RTCP on one port

  %% Re-INVITE offers come from a fork of the session and keep the mux.
  %% @timeout 5s
  UAC->>UAS: INVITE
  %% @assert.sdp.rtcp-mux present
  UAS->>UAC: 200 OK
  %% @assert.sdp.rtcp-mux present
  UAC->>UAS: ACK

  %% @timeout 5s
  %% @sdp.mode delayed
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  %% @assert.sdp.rtcp-mux present
  UAC->>UAS: ACK
  %% @assert.sdp.rtcp-mux present

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
