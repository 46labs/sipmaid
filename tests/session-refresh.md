```mermaid
sequenceDiagram
  %% @name session-refresh
  %% @description A session timer refresh mid-call (a bodyless UPDATE, RFC 4028) is answered 200 by the UAS with no step scripting it, and media continues on one SSRC. The DUT relays to the UAS directly.
  %% @tags session-timer, refresh
  %% @timeout 25s
  %% @session.refresh answer
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @participant.DUT type=passthrough target=127.0.0.1:15062 transport=udp

  participant UAC
  participant DUT
  participant UAS

  %% @timeout 5s
  UAC->>DUT: INVITE
  DUT->>UAS: INVITE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
  UAC->>DUT: ACK
  DUT->>UAS: ACK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  Note over UAC,UAS: Before the refresh

  %% The UAS answers the refresh itself; no step scripts its side.
  %% @timeout 5s
  UAC->>DUT: UPDATE
  DUT->>UAC: 200 OK

  %% @media sendrecv 2s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @assert.media both ssrc_constant
  Note over UAC,UAS: After the refresh, the same streams

  UAC->>DUT: BYE
  DUT->>UAS: BYE
  UAS->>DUT: 200 OK
  DUT->>UAC: 200 OK
```
