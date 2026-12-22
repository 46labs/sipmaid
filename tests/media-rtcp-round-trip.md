```mermaid
sequenceDiagram
  %% @name media-rtcp-round-trip
  %% @description Each side receives a report that echoes an SR it sent: RTCP flowed both ways. The 2s step ends before diago's first 5s report; the collectors keep running until each side sees its round trip.
  %% @tags media, rtcp
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
    %% @assert.media both rtcp_round_trip rtcp_report_ssrc_known rtcp_loss_none
  Note over UAC,UAS: RTCP both ways

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
