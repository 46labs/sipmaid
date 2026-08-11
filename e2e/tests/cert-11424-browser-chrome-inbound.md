```mermaid
sequenceDiagram
  %% @name cert-11424-browser-chrome-inbound
  %% @description Cert §11.4 11424 · P1 · Both · Auto A (protocol) + D — Inbound to Chrome browser. Protocol-only.
  %% @tags dut, cert, 11424, browser, chrome, protocol-only
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls srtp=sdes tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls srtp=sdes tls_insecure=true
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% NOTE: was parked on the same TLS connection-cache flake as cert-11422.
  %% Root-caused and fixed in v0.1.33/v0.1.34 (DUT advertised 0.0.0.0, so the
  %% pooled connection was never evicted). Now passes inside a full suite run.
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

  %% @media sendrecv 800ms
  %% @media.play UAC=audio/reference.wav
  %% @media.play UAS=audio/reference.wav
  %% @media.verify both
  %% @assert.media both bidirectional
  Note over UAC,UAS: Inbound to Chrome (protocol shape)

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
