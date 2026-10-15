```mermaid
sequenceDiagram
  %% @name media-rtcp-mux-declined
  %% @description The UAC runs rtcp_mux=true, the UAS does not: the answer leaves a=rtcp-mux out (RFC 5761 §5.1.1), so the UAC keeps RTCP on the RTCP port and the UAS, which reads RTCP there only, still receives it.
  %% @tags media, rtcp-mux
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp rtcp_mux=true
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  %% @assert.sdp.rtcp-mux present
  UAS->>UAC: 200 OK
  %% @assert.sdp.rtcp-mux absent
  UAC->>UAS: ACK

  %% @media sendrecv 6s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.playCount 4
  %% @assert.media both rtcp_present
  %% @assert.media both rtp_codec=PCMU
  Note over UAC,UAS: RTCP on its own port

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
