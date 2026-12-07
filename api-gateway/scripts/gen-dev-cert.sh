#!/bin/sh
# Write a self-signed certificate for localhost into certs/ (git-ignored), for local runs and CI.
# Never use it in production, and never commit certs/.
# Usage, from api-gateway/: sh scripts/gen-dev-cert.sh   (Windows: in Git Bash)
set -eu

cd "$(dirname "$0")/.."
mkdir -p certs
# keyUsage: Python 3.13+ refuses a CA certificate without it (the tests trust this one).
# Git Bash would turn "/CN=..." into a Windows path without this.
MSYS_NO_PATHCONV=1 openssl req -x509 -newkey rsa:2048 -nodes -days 30 \
    -subj "/CN=localhost" \
    -addext "subjectAltName=DNS:localhost,IP:127.0.0.1"     -addext "keyUsage=critical,digitalSignature,keyEncipherment,keyCertSign"     -addext "extendedKeyUsage=serverAuth" \
    -keyout certs/tls.key -out certs/tls.crt 2>/dev/null
echo "Wrote certs/tls.crt and certs/tls.key (self-signed, valid 30 days)"
