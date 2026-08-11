```mermaid
sequenceDiagram
  %% @name cert-11422-browser-edge-inbound
  %% @description Cert §11.4 11422 · P1 · Both · Auto A (protocol) + D — Inbound call to Edge browser. Protocol-only shape; live browser separate.
  %% @tags dut, cert, 11422, browser, edge, protocol-only
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls srtp=sdes tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.UAS bind=127.0.0.1:15063 transport=tls srtp=sdes tls_insecure=true
  %% @media.codec PCMU

  participant UAC
  participant DUT
  participant UAS

  %% NOTE: was parked on a TLS connection-cache flake — passed in isolation,
  %% failed 3/3 in-suite. Root-caused and fixed in v0.1.33/v0.1.34: the DUT
  %% advertised 0.0.0.0, so sipgo pooled the client connection under a key its
  %% read-loop cleanup never deleted and kept serving a dead handle. Now passes
  %% inside a full `just -f e2e/justfile test` run.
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
  Note over UAC,UAS: Inbound to Edge (protocol shape)

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
