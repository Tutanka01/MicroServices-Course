#!/bin/sh
# End-to-end smoke test of the File Service running in containers
# (`make dev-service`: two replicas behind a Traefik gateway, real MinIO).
#
# It follows the SAD experiments this service takes part in:
#   E1  brief in, asset in, personal link, download of the exact bytes
#   E6  who may not read a file: 401 / 403 / 404 matrix, internal routes hidden
#   R3  with one replica killed the service stays up, and the replica is
#       healthy less than 30 s after its restart (--kill)
# and checks idempotent writes (ADR-07) and compensation (SAD Figure 8) across
# the two replicas. Encryption at rest (E7) is checked by `make test-integration`.
#
# Usage: scripts/smoke.sh [--kill]
# Needs: curl, openssl, shasum or sha256sum; docker only for --kill.
#
# Environment (defaults match docker-compose.dev.yml):
#   FS_SMOKE_GATEWAY   public entry point           http://127.0.0.1:8088
#   FS_SMOKE_REPLICA1  internal routes, replica 1   http://127.0.0.1:18081
#   FS_SMOKE_REPLICA2  internal routes, replica 2   http://127.0.0.1:18082
#   FS_SMOKE_JWT_KEY   dev private key (make dev-keys)  data/dev/jwt_private.pem
#
# User tokens are signed here with the dev key that stands in for the auth
# service. They are never printed. Do not add `set -x`.
set -u

gateway=${FS_SMOKE_GATEWAY:-http://127.0.0.1:8088}
r1=${FS_SMOKE_REPLICA1:-http://127.0.0.1:18081}
r2=${FS_SMOKE_REPLICA2:-http://127.0.0.1:18082}
key=${FS_SMOKE_JWT_KEY:-data/dev/jwt_private.pem}
kill_check=no
[ "${1:-}" = "--kill" ] && kill_check=yes

company_a=a7d4e2b1-1c3f-4b5a-8e9d-2f6c0b1a3d45
company_b=b0000000-0000-4000-8000-000000000002
platform=00000000-0000-0000-0000-000000000000
user_a=3f1c2a9e-7b4d-4e2a-9c1f-5d8e6b7a1c20
user_b=5d8e6b7a-1c20-4e2a-9c1f-3f1c2a9e7b4d
run_id=$(date +%s)$$
campaign="cmp_smoke_$run_id"
task="task_smoke_$run_id"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
failures=0

# --- helpers ---

# check <what> <expected> <actual>
check() {
	if [ "$2" = "$3" ]; then
		echo "  ok    $1"
	else
		echo "  FAIL  $1: expected $2, got $3"
		# The last answer usually says why (error envelopes carry no secret).
		[ -s "$work/body" ] && echo "        last answer: $(head -c 300 "$work/body" | LC_ALL=C tr -cd '[:print:]')"
		failures=$((failures + 1))
	fi
}

sha() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

# status <curl args...>: the HTTP status; the body goes to $work/body.
status() { curl -sS -o "$work/body" -w '%{http_code}' "$@"; }

# fetch <file> <curl args...>: the HTTP status; the body goes to <file>.
fetch() {
	out=$1
	shift
	curl -sS -o "$out" -w '%{http_code}' "$@"
}

# field <name>: a string field of the JSON body of the last call.
field() { sed -n 's/.*"'"$1"'":"\([^"]*\)".*/\1/p' "$work/body"; }

b64url() { openssl base64 -A | tr '+/' '-_' | tr -d '='; }

# jwt <userId> <companyId> <role>: a user token as the auth service signs it.
jwt() {
	now=$(date +%s)
	head=$(printf '{"alg":"RS256","typ":"JWT","kid":"auth-key-1"}' | b64url)
	body=$(printf '{"userId":"%s","companyId":"%s","role":"%s","iss":"brightfield-auth","aud":"brightfield-api","iat":%s,"exp":%s}' \
		"$1" "$2" "$3" "$((now - 10))" "$((now + 600))" | b64url)
	sig=$(printf '%s.%s' "$head" "$body" | openssl dgst -sha256 -sign "$key" -binary | b64url)
	printf '%s.%s.%s' "$head" "$body" "$sig"
}

[ -r "$key" ] || {
	echo "cannot read $key: run make dev-keys (and make dev-service)" >&2
	exit 2
}

# --- fixtures ---

printf '# Launch post\n\nBrightfield helps marketing teams ship campaigns faster.\n' >"$work/post.md"
printf 'Brief of the smoke test campaign.\n' >"$work/brief.txt"
printf '\211PNG\r\n\032\n' >"$work/logo.png"
head -c 2048 /dev/urandom >>"$work/logo.png"
printf '<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>' >"$work/logo.svg"
post_sha=$(sha "$work/post.md")

# Bodies of createDownloadLink. Built with printf: some shells (bash 3.2 as
# /bin/sh on macOS) brace-expand a JSON object written inline in a command.
link_a=$(printf '{"companyId":"%s","userId":"%s"}' "$company_a" "$user_a")
link_b=$(printf '{"companyId":"%s","userId":"%s"}' "$company_b" "$user_b")

token_a=$(jwt "$user_a" "$company_a" marketing_user)
token_b=$(jwt "$user_b" "$company_b" marketing_user)
token_admin=$(jwt "$user_a" "$platform" platform_admin)

echo "File Service smoke test: gateway $gateway, replicas $r1 and $r2"

echo "Health"
check "replica 1 is ready" 200 "$(status "$r1/health/ready")"
check "replica 2 is ready" 200 "$(status "$r2/health/ready")"
check "metrics are exposed" 200 "$(status "$r1/metrics")"

echo "E1: store and read back across the replicas"
check "brief stored (replica 1)" 201 "$(status -X POST -H 'Content-Type: text/plain' --data-binary "@$work/brief.txt" \
	"$r1/internal/v1/files?companyId=$company_a&kind=brief&campaignId=$campaign&filename=brief.txt")"
brief_id=$(field fileId)
check "brief read from replica 2" 200 "$(fetch "$work/brief.out" "$r2/internal/v1/files/$brief_id/content?companyId=$company_a")"
check "brief bytes are identical" "$(sha "$work/brief.txt")" "$(sha "$work/brief.out")"

asset_url="/internal/v1/files?companyId=$company_a&kind=asset&campaignId=$campaign&taskId=$task&run=1&filename=post.md"
check "asset stored (replica 1)" 201 "$(status -X POST -H 'Content-Type: text/markdown' -H "X-Content-SHA256: $post_sha" \
	--data-binary "@$work/post.md" "$r1$asset_url")"
asset_id=$(field fileId)
check "checksum computed by the service" "$post_sha" "$(field sha256)"
check "same task again on replica 2 is a replay (ADR-07)" 200 "$(status -X POST -H 'Content-Type: text/markdown' \
	--data-binary "@$work/brief.txt" "$r2$asset_url")"
check "the replay returns the first file" "$asset_id" "$(field fileId)"
check "metadata carries the kind" asset "$(status "$r2/internal/v1/files/$asset_id?companyId=$company_a" >/dev/null && field kind)"

echo "E1: personal link and download through the gateway"
check "link created by the campaign-manager call" 201 "$(status -X POST -H 'Content-Type: application/json' \
	-d "$link_a" "$r1/internal/v1/files/$asset_id/download-links")"
link=$(field url)
check "download with the link" 200 "$(curl -sS -D "$work/headers" -o "$work/post.out" -w '%{http_code}' "$gateway$link")"
check "downloaded bytes are identical" "$post_sha" "$(sha "$work/post.out")"
check "served as an attachment" 1 "$(grep -ci '^content-disposition: attachment' "$work/headers")"
check "nosniff is set" 1 "$(grep -ci '^x-content-type-options: nosniff' "$work/headers")"
check "download with the user JWT" 200 "$(status -H "Authorization: Bearer $token_a" "$gateway/api/v1/files/$asset_id/download")"

echo "E6: who may not read the file"
download="$gateway/api/v1/files/$asset_id/download"
check "no credential -> 401" 401 "$(status "$download")"
check "garbage download token -> 401" 401 "$(status "$download?token=abc.def.ghi")"
check "user JWT used as a download token -> 401" 401 "$(status "$download?token=$token_a")"
check "link of the asset used for the brief -> 401" 401 "$(status "$gateway/api/v1/files/$brief_id/download?${link#*\?}")"
check "user of another company -> 404" 404 "$(status -H "Authorization: Bearer $token_b" "$download")"
check "platform admin -> 403" 403 "$(status -H "Authorization: Bearer $token_admin" "$download")"
check "another company on the internal route -> 404" 404 "$(status "$r1/internal/v1/files/$asset_id/content?companyId=$company_b")"
check "link for another company -> 404" 404 "$(status -X POST -H 'Content-Type: application/json' \
	-d "$link_b" "$r1/internal/v1/files/$asset_id/download-links")"

echo "E6: the gateway only routes /api/v1/files (D12)"
check "internal route through the gateway -> 404" 404 "$(status "$gateway/internal/v1/files/$asset_id?companyId=$company_a")"
check "internal upload through the gateway -> 404" 404 "$(status -X POST -H 'Content-Type: text/plain' \
	--data-binary "@$work/brief.txt" "$gateway/internal/v1/files?companyId=$company_a&kind=brief&campaignId=$campaign")"
check "metrics through the gateway -> 404" 404 "$(status "$gateway/metrics")"
check "health through the gateway -> 404" 404 "$(status "$gateway/health/ready")"
check "forwarded request on an internal route -> 404" 404 "$(status -H 'X-Forwarded-For: 203.0.113.7' \
	"$r1/internal/v1/files/$asset_id?companyId=$company_a")"

echo "Logo upload through the gateway (D11)"
check "PNG logo with the user JWT" 201 "$(status -X POST -H "Authorization: Bearer $token_a" -H 'Content-Type: image/png' \
	--data-binary "@$work/logo.png" "$gateway/api/v1/files/logos?filename=logo.png")"
logo_id=$(field fileId)
check "auth-company sees kind logo" logo "$(status "$r2/internal/v1/files/$logo_id?companyId=$company_a" >/dev/null && field kind)"
check "SVG logo -> 415" 415 "$(status -X POST -H "Authorization: Bearer $token_a" -H 'Content-Type: image/svg+xml' \
	--data-binary "@$work/logo.svg" "$gateway/api/v1/files/logos")"
check "logo without token -> 401" 401 "$(status -X POST -H 'Content-Type: image/png' --data-binary "@$work/logo.png" "$gateway/api/v1/files/logos")"
check "logo as platform admin -> 403" 403 "$(status -X POST -H "Authorization: Bearer $token_admin" -H 'Content-Type: image/png' \
	--data-binary "@$work/logo.png" "$gateway/api/v1/files/logos")"

echo "Compensation (SAD Figure 8)"
check "delete run 1 of the task (replica 2)" 200 "$(status -X DELETE "$r2/internal/v1/files?companyId=$company_a&taskId=$task&run=1")"
check "one file deleted" '{"deleted":1}' "$(cat "$work/body")"
check "asset gone on replica 1" 404 "$(status "$r1/internal/v1/files/$asset_id/content?companyId=$company_a")"
check "its link no longer works" 404 "$(status "$gateway$link")"
check "the brief is untouched" 200 "$(status "$r1/internal/v1/files/$brief_id?companyId=$company_a")"
check "second delete is a no-op" '{"deleted":0}' "$(status -X DELETE "$r1/internal/v1/files?companyId=$company_a&taskId=$task&run=1" >/dev/null && cat "$work/body")"
check "the task can store again" 201 "$(status -X POST -H 'Content-Type: text/markdown' --data-binary "@$work/post.md" "$r1$asset_url")"
check "delete the campaign" 200 "$(status -X DELETE "$r1/internal/v1/files?companyId=$company_a&campaignId=$campaign")"
check "brief and asset deleted" '{"deleted":2}' "$(cat "$work/body")"

if [ "$kill_check" = yes ]; then
	echo "R3: one replica is killed, the service stays up, the replica comes back"
	victim=$(docker ps --filter 'label=com.docker.compose.service=file-service' --format '{{.Names}}' | sort | head -n 1)
	if [ -z "$victim" ]; then
		echo "  FAIL  no file-service container found"
		failures=$((failures + 1))
	else
		docker kill --signal KILL "$victim" >/dev/null
		# At the very instant of the kill a request can still be sent to the dead
		# replica (the gateway learns about it a moment later): this is measured
		# and shown, not required. After two seconds every request must succeed.
		first=0
		for _ in 1 2 3 4 5; do
			[ "$(status --max-time 5 -H "Authorization: Bearer $token_a" "$gateway/api/v1/files/$logo_id/download" 2>/dev/null)" = 200 ] && first=$((first + 1))
		done
		echo "  info  $first of 5 downloads succeeded right after the kill"
		sleep 2
		served=0
		for _ in 1 2 3 4 5 6 7 8 9 10; do
			[ "$(status --max-time 5 -H "Authorization: Bearer $token_a" "$gateway/api/v1/files/$logo_id/download")" = 200 ] && served=$((served + 1))
		done
		check "the gateway serves with one replica down (10 downloads)" 10 "$served"

		# Docker counts `docker kill` as a manual stop: the restart policy does
		# not apply, so the replica is started by hand here. What is measured is
		# the time the service needs to be healthy again once restarted.
		start=$(date +%s)
		docker start "$victim" >/dev/null
		healthy=no
		while [ $(($(date +%s) - start)) -lt 60 ]; do
			if [ "$(docker inspect -f '{{.State.Health.Status}}' "$victim" 2>/dev/null)" = healthy ]; then
				healthy=yes
				break
			fi
			sleep 1
		done
		took=$(($(date +%s) - start))
		check "$victim is healthy again" yes "$healthy"
		if [ "$took" -lt 30 ]; then
			echo "  ok    restart to healthy in $took s (R3: less than 30 s)"
		else
			echo "  FAIL  restart to healthy in $took s (R3: less than 30 s)"
			failures=$((failures + 1))
		fi
	fi
fi

echo
if [ "$failures" -eq 0 ]; then
	echo "smoke test passed"
else
	echo "smoke test FAILED: $failures check(s)"
	exit 1
fi
