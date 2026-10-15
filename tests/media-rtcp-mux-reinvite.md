```mermaid
sequenceDiagram
  %% @name media-rtcp-mux-reinvite
  %% @description The UAC (rtcp_mux=true) follows each committed exchange: the UAS claims a=rtcp-mux in SDP only, then re-INVITEs drop and restore it. Whenever the latest exchange lacks it, the UAC's RTCP must reach the UAS's RTCP port, the only one a plain UAS reads, whether the UAC answered (sent) or offered (received) that exchange.
  %% @tags media, rtcp-mux, reinvite
  %% @timeout 40s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp rtcp_mux=true
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  %% @sdp.rtcp-mux true
  UAS->>UAC: 200 OK
  %% @assert.sdp.rtcp-mux present
  UAC->>UAS: ACK

  %% The UAS's offer lacks the mux, so the UAC's answer does too.
  %% @timeout 5s
  UAS->>UAC: INVITE
  UAC->>UAS: 200 OK
  %% @assert.sdp.rtcp-mux absent
  UAS->>UAC: ACK

  %% @media sendrecv 6s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.playCount 4
  %% @assert.media UAS rtcp_present
  Note over UAC,UAS: RTCP after an answer without mux

  %% @timeout 5s
  %% @sdp.rtcp-mux true
  UAS->>UAC: INVITE
  UAC->>UAS: 200 OK
  %% @assert.sdp.rtcp-mux present
  UAS->>UAC: ACK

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
  %% @assert.media UAS rtcp_present
  Note over UAC,UAS: RTCP after an offer answered without mux

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
