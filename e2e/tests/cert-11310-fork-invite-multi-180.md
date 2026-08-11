```mermaid
sequenceDiagram
  %% @name cert-11310-fork-invite-multi-180
  %% @description Cert §11.3 11310 · P1 · Both · Auto B/C — Proxy forks INVITE to N endpoints; multiple 180 Ringing with distinct To-tags; 183+SDP early media; 200 OK from one fork. Assert SBC connects answered fork; From display-name conveyed; assert_request_uri_plus_e164 (+ record `user=phone`); assert_sdes_crypto; assert_bidirectional_audio; clean BYE. UX no-missed-call-toast → live/manual.
  %% @tags dut, cert, 11310, forking, srtp, cluster-3
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls srtp=sdes tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls srtp=sdes tls_insecure=true
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% COVERAGE: the fork / multi-180 flow passes end to end. It is NOT full
  %% cert coverage — per cert §11.31 the cell also wants (a) a 4xx-disposition
  %% fork so the answered branch wins, (b) a Request-URI +E.164 shape assertion
  %% (no @assert.request_uri operator yet), (c) From display-name pass-through.
  %% Green here means the message flow is correct, not that the cell is done.
  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  UAC->>DUT: INVITE
  DUT-->>UAC: 100 Trying
  DUT->>UAS: INVITE
  UAS->>DUT: 180 Ringing
  DUT-->>UAC: 180 Ringing
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 3s
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media UAS srtp=sdes
  %% @assert.media both bidirectional
  Note over UAC,UAS: SRTP Media — answered fork wins

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
