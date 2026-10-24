```mermaid
sequenceDiagram
  %% @name media-stale-rtp
  %% @description RTP received while no step reads it is discarded, not read by the next step as its own
  %% @tags media
  %% @timeout 30s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp
  %% @media.codec PCMU

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% Nothing on UAC reads this step's RTP, as with a DUT that fills
  %% silence with comfort noise toward a leg no step judges.
  %% @media sendrecv 3s
  %% @media.play UAS=audio/tone-440.wav
  Note over UAC,UAS: RTP nobody reads

  %% A backlog of the 440 Hz tone ahead of this step's 880 Hz one would
  %% push it past the correlator's half-second lag window.
  %% @media sendrecv 3s
  %% @media.play UAS=audio/tone-880.wav
  %% @media.verify uac
  Note over UAC,UAS: Only this step's RTP

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
