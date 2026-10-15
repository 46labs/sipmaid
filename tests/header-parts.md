```mermaid
sequenceDiagram
  %% @name header-parts
  %% @description Header URI parts, value selectors and same-message references
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  participant UAC
  participant UAS

  %% @timeout 5s
  %% @header Record-Route: <sip:127.0.0.1:15062;lr;hop=1>, <sip:127.0.0.1:15062;lr;hop=2>
  %% @header History-Info: <sip:+15551234567@example.com>;index=1, <sip:uas@example.com>;index=1.1
  UAC->>UAS: INVITE
  %% @assert.ruri.user equals uas
  %% @assert.ruri.hosttype equals ipv4
  %% @assert.header Contact.user equals uac
  %% @assert.header Contact.hosttype equals ipv4
  %% @assert.header Via.param.branch format ^z9hG4bK
  %% @assert.header Record-Route[*].host equals {msg.Contact.host}
  %% @assert.header Record-Route[2].uriparam.hop equals 2
  %% @assert.header History-Info[*].param.index format ^1(\.1)?$
  %% @assert.header History-Info[1].user format ^\+1[0-9]{10}$
  %% @assert.header From.param.tag present
  %% @assert.header To.param.tag absent
  UAS-->>UAC: 100 Trying
  UAS->>UAC: 200 OK
  %% @assert.header To.param.tag present
  %% @assert.header Contact.user equals uas
  %% @assert.header Record-Route[*].hosttype equals ipv4
  UAC->>UAS: ACK

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
