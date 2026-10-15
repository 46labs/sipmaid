```mermaid
sequenceDiagram
  %% @name dut-srtp-hold
  %% @description SDES call held with a=inactive: SRTCP keeps flowing through the hold, SRTP resumes encrypted (cert 11411)
  %% @tags dut, media, srtp, hold
  %% @timeout 40s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls srtp=sdes tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls srtp=sdes tls_insecure=true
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

  %% @media sendrecv 2s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media both bidirectional srtp_secure
  Note over UAC,UAS: Before hold

  %% @sdp.direction inactive
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  %% @assert.sdp.direction equals inactive
  %% @assert.body absent c=IN IP4 0.0.0.0
  UAS->>DUT: 200 OK
  %% @assert.sdp.direction equals inactive
  DUT->>UAC: 200 OK
  %% @assert.sdp.direction equals inactive
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 6s
  %% @assert.media both srtcp_present
  Note over UAC,UAS: Held

  %% @sdp.direction sendrecv
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @assert.media both bidirectional srtp_secure
  Note over UAC,UAS: Resumed

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
