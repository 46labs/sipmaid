```mermaid
sequenceDiagram
  %% @name ng911-duplicate-sdp-part
  %% @description A UA emitting two application/sdp parts is detectable by part count. Reproduces the FreeSWITCH duplicate-SDP-part defect without needing FreeSWITCH.
  %% @tags dut, ng911, multipart, tls, negative
  %% @timeout 25s
  %% @participant.UAC bind=127.0.0.1:15061 transport=tls tls_insecure=true
  %% @participant.DUT type=passthrough target=127.0.0.1:5061 transport=tls
  %% @participant.PSAP bind=127.0.0.1:15063 transport=tls tls_insecure=true

  participant UAC
  participant DUT
  participant PSAP

  %% @timeout 5s
  %% @header From-User: +15551234567
  %% @header To-User: +18005551234
  %% @body.part application/sdp generated
  %% @body.part application/sdp file=e2e/fixtures/second-sdp.sdp
  %% @body.part application/pidf+xml file=e2e/fixtures/pidf-lo.xml cid=target123@atlanta.example.com
  UAC->>DUT: INVITE

  DUT-->>UAC: 100 Trying

  DUT->>PSAP: INVITE
  %% @assert.body.parts count 3
  %% @assert.body.part application/sdp count 2
  %% @assert.body.part application/pidf+xml count 1
```
