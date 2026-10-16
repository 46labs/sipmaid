```mermaid
sequenceDiagram
  %% @name assert-every
  %% @description Rules checked on every received message a filter matches, not only the annotated steps
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @assert.every requests header Via count 1
  %% @assert.every at=UAC responses header Contact[*].hosttype equals ipv4
  %% @assert.every at=UAS INVITE ruri.user equals uas
  %% @assert.every 2xx header To.param.tag present
  %% @assert.every INVITE,BYE header Max-Forwards present

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS-->>UAC: 100 Trying
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
