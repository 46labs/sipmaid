# Multi-arch OpenSIPS build — compiles from source so arm64 is real,
# not amd64 emulated under QEMU. The official opensips/opensips:3.6
# is amd64-only because apt.opensips.org only ships i386/amd64.
ARG OPENSIPS_REF=3.6

FROM debian:bookworm-slim AS builder
ARG OPENSIPS_REF
ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update && apt-get install -y --no-install-recommends \
        git ca-certificates pkg-config \
        build-essential bison flex autoconf automake libtool libncurses-dev \
        libwolfssl-dev libpq-dev libjson-c-dev \
        librdkafka-dev libmicrohttpd-dev libcurl4-openssl-dev \
        libxml2-dev uuid-dev libsqlite3-dev libpcre3-dev \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src
RUN git clone --depth 1 --branch "${OPENSIPS_REF}" --recurse-submodules --shallow-submodules \
        https://github.com/OpenSIPS/opensips.git .

# Upstream bug: modules/cgrates/cgrates.c declares an empty {} initializer for
# the flexible-array modparam dependencies. The parser at sr_module_deps.c:174
# walks past the array until script_param == NULL; on amd64 the trailing
# rodata happens to be zero, on arm64 it isn't, causing a segfault on first
# modparam dispatch. Insert the missing { NULL, NULL } terminator.
RUN sed -i 's|{ /\* modparam dependencies \*/|{ /* modparam dependencies */ { NULL, NULL },|' \
        modules/cgrates/cgrates.c

# `make all install` builds the default module set (dialog, drouting, registrar,
# rr, sl, tm, sipmsgops, mi_fifo, mi_datagram, etc). `include_modules=` opts in
# the modules with external deps that PEE relies on.
ARG OPENSIPS_INCLUDE_MODULES="db_postgres tls_wolfssl tls_mgm proto_tls json event_kafka httpd mi_http cgrates uuid prometheus rest_client"

RUN make -j"$(nproc)" include_modules="${OPENSIPS_INCLUDE_MODULES}" \
        PREFIX=/usr LIBDIR=lib cfg_target=/etc/opensips/ all \
 && make include_modules="${OPENSIPS_INCLUDE_MODULES}" \
        PREFIX=/usr LIBDIR=lib cfg_target=/etc/opensips/ BASEDIR=/install install

FROM debian:bookworm-slim
ENV DEBIAN_FRONTEND=noninteractive

ARG OPENSIPS_CLI_REF=0.3.5

RUN apt-get update && apt-get install -y --no-install-recommends \
        sipsak ngrep sngrep iproute2 tcpdump ca-certificates openssl \
        curl iputils-ping dnsutils net-tools netcat-openbsd procps \
        libwolfssl-dev libpq5 libjson-c5 librdkafka1 libmicrohttpd12 \
        libcurl4 libxml2 libuuid1 libsqlite3-0 libpcre3 \
        python3 libmariadb3 \
    && apt-get install -y --no-install-recommends \
        python3-pip python3-dev git \
        gcc default-libmysqlclient-dev pkg-config \
    && pip3 install --no-cache-dir --break-system-packages \
        "git+https://github.com/OpenSIPS/opensips-cli.git@${OPENSIPS_CLI_REF}" \
    && apt-get purge -y --auto-remove \
        python3-pip python3-dev git gcc default-libmysqlclient-dev pkg-config \
    && apt-get clean && rm -rf /var/lib/apt/lists/* \
    && groupadd -r opensips && useradd -r -g opensips -d /var/run/opensips opensips \
    && mkdir -p /var/run/opensips && chown opensips:opensips /var/run/opensips

COPY --from=builder /install/ /

USER opensips
