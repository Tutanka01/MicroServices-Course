#!/bin/sh
# Prepares the local files that docker-compose.yml needs, without overwriting any of them.
# Every file written here is git-ignored. Values of secrets are never printed.
#
#   sh scripts/dev-setup.sh
#
# On Windows: scripts\dev-setup.cmd (scripts/dev-setup.ps1 writes the same files; keep them in step).
# Needs openssl and jq. Run it again at any time: it only creates what is missing (and a new
# gateway certificate when the old one expires, a new API URL in WebFrontEnd/.env when the
# old one is stale).
set -eu

cd "$(dirname "$0")/.."
umask 077

# 1. Root .env: File Service secrets (random) + the settings of .env.example.
if [ -e .env ]; then
	echo ".env already exists, keeping it"
	# A file edited by hand may have no final newline: the next line appended would join it.
	[ -z "$(tail -c 1 .env)" ] || echo >>.env
	sh file-service/deploy/minio/gen-dev-env.sh .env >/dev/null # adds a missing token, if any
	# Settings added to .env.example since .env was written: appended with their default value,
	# so step 5 and scripts/check-dev-setup.py see them (compose has the same defaults).
	sed -n 's/^\([A-Za-z_][A-Za-z0-9_]*\)=.*/\1/p' .env.example | while read -r name; do
		if ! grep -q "^$name=" .env; then
			grep "^$name=" .env.example >>.env
			echo ".env: added $name from .env.example"
		fi
	done
else
	sh file-service/deploy/minio/gen-dev-env.sh .env >/dev/null
	{
		echo
		cat .env.example
	} >>.env
	echo "wrote .env (File Service secrets not shown)"
fi

# 2. Broker users: the definitions of message-broker/ only hold password hashes, so every
#    machine gets its own random passwords (BROKER_PASSWORD_<USER> in .env) and a local copy
#    of the definitions with their hashes. Topology, users and permissions stay those of
#    message-broker/. Rebuilt at each run, so a change in message-broker/ is picked up.
command -v jq >/dev/null 2>&1 || {
	echo "jq is required" >&2
	exit 1
}
definitions=message-broker/$(sed -n 's/^BRIGHTFIELD_BROKER_DEFINITIONS=//p' .env | tail -n 1)
[ "$definitions" = message-broker/ ] && definitions=message-broker/definitions.json
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp "$definitions" "$work/definitions.json"
for user in $(jq -r '.users[].name' "$definitions"); do
	var=BROKER_PASSWORD_$(echo "$user" | tr 'a-z-' 'A-Z_')
	if ! grep -q "^$var=" .env; then
		echo "$var=$(openssl rand -hex 16)" >>.env
	fi
	password=$(sed -n "s/^$var=//p" .env | tail -n 1)
	# RabbitMQ rabbit_password_hashing_sha256: base64(salt + sha256(salt + password)), 4-byte salt.
	openssl rand 4 >"$work/salt"
	{
		cat "$work/salt"
		printf '%s' "$password"
	} | openssl dgst -sha256 -binary >"$work/digest"
	hash=$(cat "$work/salt" "$work/digest" | openssl base64 -A)
	jq --arg user "$user" --arg hash "$hash" \
		'(.users[] | select(.name == $user)).password_hash = $hash' \
		"$work/definitions.json" >"$work/next.json"
	mv "$work/next.json" "$work/definitions.json"
done
cp "$work/definitions.json" deploy/rabbitmq/definitions.local.json
# Read by the rabbitmq user of the container (bind mounts keep the host permissions). An explicit
# chmod: cp gives a new file the mode of its source (600 here) and keeps the mode of an old one.
chmod 644 deploy/rabbitmq/definitions.local.json
echo "wrote deploy/rabbitmq/definitions.local.json from $definitions (broker passwords in .env, not shown)"

# 3. JWT key pair of the auth service: private key for auth-company only, public key for the others.
if [ -e auth-service/keys/jwt_private.pem ]; then
	echo "auth-service/keys/ already has a key pair, keeping it"
else
	mkdir -p auth-service/keys
	openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 \
		-out auth-service/keys/jwt_private.pem 2>/dev/null
	openssl pkey -in auth-service/keys/jwt_private.pem -pubout -out auth-service/keys/jwt_public.pem
	# Read by the non-root users of the containers (bind mounts keep the host permissions).
	chmod 644 auth-service/keys/jwt_private.pem auth-service/keys/jwt_public.pem
	echo "wrote auth-service/keys/jwt_private.pem and jwt_public.pem"
fi

# 4. Env files of the services that have a compose snippet.
cm_env=CampaignManager/.env.campaign-manager
if [ -e "$cm_env" ]; then
	echo "$cm_env already exists, keeping it"
else
	# RABBITMQ_URL is set by docker-compose.yml from .env (BROKER_PASSWORD_CAMPAIGN_MANAGER).
	cp CampaignManager/.env.example "$cm_env"
	echo "wrote $cm_env"
fi

gw_env=campaign-generation-worker/.env.generation-worker
if [ -e "$gw_env" ]; then
	echo "$gw_env already exists, keeping it"
else
	# GW_AMQP_PASSWORD is set by docker-compose.yml from .env (BROKER_PASSWORD_GENERATION_WORKER).
	cp campaign-generation-worker/.env.example "$gw_env"
	echo "wrote $gw_env"
fi

# 5. Frontend: the API base URL is read when the image is built. Same origin as the web app:
#    https://localhost, with the port only when it is not 443. An empty value (same origin)
#    works too. Any other value is left over from an older setup (http://localhost:8080
#    before HTTPS, or another port): the built app would fail on every call, so it is
#    replaced. The file holds no secret; its other lines are kept.
port=$(sed -n 's/^BRIGHTFIELD_HTTPS_PORT=//p' .env | tail -n 1)
case ${port:-443} in
443) url=https://localhost ;;
*) url=https://localhost:$port ;;
esac
fe_env=WebFrontEnd/.env
if [ -e "$fe_env" ]; then
	current=$(sed -n 's/^VITE_API_BASE_URL=//p' "$fe_env" | tail -n 1)
	if [ -z "$current" ] || [ "$current" = "$url" ]; then
		echo "$fe_env already exists, keeping it"
	else
		(
			umask 022
			{
				grep -v '^VITE_API_BASE_URL=' "$fe_env" || true
				echo "VITE_API_BASE_URL=$url"
			} >"$work/frontend.env"
		)
		mv "$work/frontend.env" "$fe_env"
		echo "$fe_env: VITE_API_BASE_URL was $current, now $url (rebuild web-frontend)"
	fi
else
	(
		umask 022
		echo "VITE_API_BASE_URL=$url" >"$fe_env"
	)
	echo "wrote $fe_env"
fi

# 6. HTTPS certificate of the gateway: self-signed for localhost, valid 30 days, in
#    api-gateway/certs/. A new one only when it is missing or expires within a day.
crt=api-gateway/certs/tls.crt
if [ -e "$crt" ] && [ -e api-gateway/certs/tls.key ] &&
	openssl x509 -checkend 86400 -noout -in "$crt" >/dev/null 2>&1; then
	echo "api-gateway/certs/ already has a valid certificate, keeping it"
else
	sh api-gateway/scripts/gen-dev-cert.sh >/dev/null
	echo "wrote api-gateway/certs/tls.crt and tls.key"
fi

printf "\nThen: docker compose up -d --build, and open https://localhost\n"
