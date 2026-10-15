```mermaid
sequenceDiagram
  %% @name anonymous-from
  %% @description Anonymous From with asserted identity, kept for the life of the dialog
  %% @tags signaling, identity
  %% @timeout 15s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.RELAY type=passthrough target=127.0.0.1:15062 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp

  %% RELAY is the UAC's next hop, aimed at the UAS, and relays nothing. A step
  %% from an uncontrolled sender is an expect at the receiver, so the UAS can
  %% assert what arrived; a step between two controlled endpoints has no wait.
  participant UAC
  participant RELAY
  participant UAS

  %% @timeout 5s
  %% @header From-User: anonymous
  %% @header From-Host: anonymous.invalid
  %% @header From-Display: Anonymous
  %% @header P-Asserted-Identity: <sip:+15551234567@carrier.example>
  %% @header Privacy: id
  UAC->>RELAY: INVITE
  RELAY->>UAS: INVITE
  %% @assert.header From contains "Anonymous" <sip:anonymous@anonymous.invalid>
  %% @assert.ruri equals sip:relay@127.0.0.1:15062
  %% @assert.header P-Asserted-Identity contains <sip:+15551234567@carrier.example>
  %% @assert.header Privacy contains id
  UAS->>RELAY: 200 OK
  RELAY->>UAC: 200 OK
  UAC->>RELAY: ACK
  RELAY->>UAS: ACK

  UAC->>RELAY: BYE
  RELAY->>UAS: BYE
  %% @assert.header From contains "Anonymous" <sip:anonymous@anonymous.invalid>
  UAS->>RELAY: 200 OK
  RELAY->>UAC: 200 OK
```
