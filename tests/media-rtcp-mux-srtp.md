```mermaid
sequenceDiagram
  %% @name media-rtcp-mux-srtp
  %% @description rtcp_mux=true under SDES-SRTP: SRTCP shares the RTP port, told apart by its clear header, and diago still decrypts what the demux hands it. diago reports RTCP every 5s, so the 1.5s tones play four times.
  %% @tags media, rtcp-mux, srtp
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp rtcp_mux=true srtp=sdes
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp rtcp_mux=true srtp=sdes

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

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
