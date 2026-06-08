#!/bin/sh
set -e

# Generate self-signed RSA cert on first boot if not present. The cert
# persists in the opensips-certs Docker volume across container restarts.
# RSA (not ECDSA) for wolfSSL compatibility; SAN includes 127.0.0.1 so
# clients dialing the loopback bind validate the SAN.
CERT_DIR=/etc/opensips/certs
if [ ! -f "$CERT_DIR/cert.pem" ]; then
    mkdir -p "$CERT_DIR"
    openssl req -x509 -newkey rsa:2048 -nodes -days 365 \
        -keyout "$CERT_DIR/key.pem" -out "$CERT_DIR/cert.pem" \
        -subj "/CN=sipmaid-dut" \
        -addext "subjectAltName=IP:127.0.0.1,DNS:sipmaid-dut" \
        2>/dev/null
    chmod 600 "$CERT_DIR/key.pem"
fi

exec opensips -F -m 128 -M 8
