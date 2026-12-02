```mermaid
sequenceDiagram
  %% @name media-cn-in-speech
  %% @description cn_in_speech_absent holds across talkspurts: the CN sent in the pauses between plays is not in an audio frame's slot.
  %% @tags media, cn
  %% @timeout 20s
  %% @participant.UAC bind=127.0.0.1:15060 transport=udp cn=true
  %% @participant.UAS bind=127.0.0.1:15062 transport=udp cn=true
  %% @media.send_cn true

  participant UAC
  participant UAS

  %% @timeout 5s
  UAC->>UAS: INVITE
  UAS->>UAC: 200 OK
  UAC->>UAS: ACK

  %% @media sendrecv 6s
  %% @media.play UAC=audio/tone-440.wav
  %% @media.play UAS=audio/tone-880.wav
  %% @media.playCount 3
  %% @media.playGap 300ms
  %% @assert.media both cn_present cn_in_speech_absent
  Note over UAC,UAS: Talkspurts with CN in the pauses

  UAC->>UAS: BYE
  UAS->>UAC: 200 OK
```
