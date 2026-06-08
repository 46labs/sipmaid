```mermaid
sequenceDiagram
  %% @name dut-options
  %% @description OPTIONS to DUT itself — replied locally by the DUT short-circuit
  %% @tags dut, signaling
  %% @timeout 10s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:5060 transport=udp

  participant UAC
  participant DUT

  %% @timeout 5s
  UAC->>DUT: OPTIONS
  DUT-->>UAC: 200 OK
```
