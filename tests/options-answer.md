```mermaid
sequenceDiagram
  %% @name options-answer
  %% @description Under @options.answer a scripted OPTIONS still reaches its step: the step's 200 goes out, without the Allow an automatic answer carries, and none is counted
  %% @timeout 30s
  %% @options.answer 503
  %% @assert.options count 0
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: OPTIONS
  UAS->>UAC: 200 OK

  %% @options.answer UAS=none
  %% @timeout 5s
  UAC->>UAS: OPTIONS
  UAS->>UAC: 200 OK
```
