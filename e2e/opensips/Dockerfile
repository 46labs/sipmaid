# Multi-arch OpenSIPS build — compiles from source so arm64 is real,
# not amd64 emulated under QEMU. The official opensips/opensips:3.6
# is amd64-only because apt.opensips.org only ships i386/amd64.
#
# Pinned to the commit PEE builds (3.6 branch, 39 commits past 3.6.9): it
# carries the proto_wss TLS-handshake fix 78b0f3d346, which is not in any tag
# yet. Move to the 3.6.10 tag once cut. Full hash: fetch by commit refuses an
# abbreviated one.
ARG OPENSIPS_REF=549bcf0a5caaebd4b92e769ba02de9735d43c16c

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
# Fetch by commit: git clone --branch takes only branch and tag names.
RUN git init -q . \
 && git remote add origin https://github.com/OpenSIPS/opensips.git \
 && git fetch -q --depth 1 origin "${OPENSIPS_REF}" \
 && git checkout -q FETCH_HEAD \
 && git submodule update -q --init --recursive --depth 1

# Upstream bug: modules/cgrates/cgrates.c declares an empty {} initializer for
# the flexible-array modparam dependencies. The parser at sr_module_deps.c:174
# walks past the array until script_param == NULL; on amd64 the trailing
# rodata happens to be zero, on arm64 it isn't, causing a segfault on first
# modparam dispatch. Insert the missing { NULL, NULL } terminator.
RUN sed -i 's|{ /\* modparam dependencies \*/|{ /* modparam dependencies */ { NULL, NULL },|' \
        modules/cgrates/cgrates.c

# `make all install` builds the default module set (dialog, drouting, registrar,
# rr, sl, tm, sipmsgops, nathelper, mi_fifo, mi_datagram, etc). `include_modules=`
# opts in the modules with external deps that PEE relies on; proto_wss (SIP over
# secure WebSocket) links the TLS library.
ARG OPENSIPS_INCLUDE_MODULES="db_postgres tls_wolfssl tls_mgm proto_tls proto_wss json event_kafka httpd mi_http cgrates uuid prometheus rest_client"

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
