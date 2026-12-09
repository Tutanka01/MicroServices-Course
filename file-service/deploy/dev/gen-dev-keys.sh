#!/bin/sh
# Generates a local RSA key pair that stands in for the auth service in
# development: the File Service reads the public key (FS_JWT_PUBLIC_KEY_PATH)
# and the smoke scripts sign test user tokens with the private key.
#
# The keys are local to this machine, written under data/ (git-ignored) and
# never printed. Existing keys are kept. In the team stack the real public key
# of the auth service is mounted instead; this pair is never used there.
#
# Usage: deploy/dev/gen-dev-keys.sh [output directory, default data/dev]
set -eu

dir=${1:-data/dev}
private="$dir/jwt_private.pem"
public="$dir/jwt_public.pem"

if [ -e "$private" ] && [ -e "$public" ]; then
	echo "$dir already holds a dev key pair, keeping it"
	exit 0
fi
command -v openssl >/dev/null 2>&1 || {
	echo "openssl is required to generate the dev keys" >&2
	exit 1
}

umask 077
mkdir -p "$dir"
# 3072 bits, like the auth service (JWT_CONTRACT.md §1).
openssl genrsa -out "$private" 3072 2>/dev/null
openssl rsa -in "$private" -pubout -out "$public" 2>/dev/null
# The public key is mounted into the container, which runs as another user.
chmod 644 "$public"
echo "wrote $private and $public (content not shown)"
