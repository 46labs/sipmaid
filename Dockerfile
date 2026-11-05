# Built by GoReleaser (dockers_v2) from its prebuilt binaries; not a
# standalone build. Run with --network host: SIP and RTP bind host ports.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
ARG TARGETPLATFORM
COPY $TARGETPLATFORM/sipmaid /usr/bin/sipmaid
WORKDIR /work
ENTRYPOINT ["/usr/bin/sipmaid"]
