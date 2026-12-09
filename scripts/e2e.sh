#!/bin/sh
# End-to-end check of the whole platform, through the gateway only, like a user would:
#   register → login → logo + brand profile → campaign → brief → analysis → generation job
#   → package → ZIP download, then checks the ZIP against its manifest.
#
# Needs the stack running (sh scripts/dev-setup.sh && docker compose up -d --build) and
# curl, jq, unzip, python3. Each run creates its own random account, so it can run again.
#
#   sh scripts/e2e.sh                     # gateway on https://127.0.0.1, redirect on :8080
#   GATEWAY=https://host:port GATEWAY_HTTP=http://host:port sh scripts/e2e.sh
#
# The gateway certificate is self-signed (scripts/dev-setup.sh): curl trusts only that one.
set -eu

G=${GATEWAY:-https://127.0.0.1}
G_HTTP=${GATEWAY_HTTP:-http://127.0.0.1:8080}
CACERT=${E2E_CACERT:-$(cd "$(dirname "$0")/.." && pwd)/api-gateway/certs/tls.crt}
READY_TIMEOUT=${E2E_READY_TIMEOUT:-240} # seconds for the stack to answer
FLOW_TIMEOUT=${E2E_FLOW_TIMEOUT:-180}   # seconds for the analysis, then for the job
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

step() { printf '\n== %s\n' "$*"; }
fail() {
	echo "FAIL: $*" >&2
	exit 1
}

# call METHOD PATH EXPECTED_STATUS [curl args...]: body in $work/body, fails on another status.
call() {
	method=$1 path=$2 expected=$3
	shift 3
	status=$(curl -s --cacert "$CACERT" -o "$work/body" -w '%{http_code}' -X "$method" "$@" "$G$path") ||
		status=000
	if [ "$status" != "$expected" ]; then
		echo "$method $path: expected $expected, got $status" >&2
		head -c 500 "$work/body" >&2 || true
		echo >&2
		fail "$method $path"
	fi
}

# 1. Every public route answers (Traefik only routes to healthy containers).
step "waiting for the stack (up to ${READY_TIMEOUT}s)"
deadline=$(($(date +%s) + READY_TIMEOUT))
for route in "GET /api/v1/auth/login 405" "GET /api/v1/company/profile 401" \
	"GET /api/v1/guidelines/LINKEDIN 401" "GET /api/v1/campaigns 401" \
	"GET /api/v1/files/x/download 400" "GET / 200"; do
	set -- $route
	until [ "$(curl -s --cacert "$CACERT" -o /dev/null -w '%{http_code}' -X "$1" "$G$2")" = "$3" ]; do
		[ "$(date +%s)" -lt "$deadline" ] || fail "$1 $2 never answered $3"
		sleep 2
	done
	echo "ok  $1 $2 -> $3"
done

# HTTP only redirects to HTTPS, keeping the path (the gateway's own tests cover the rest).
redirect=$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' "$G_HTTP/api/v1/campaigns?x=1")
case $redirect in
"301 https://127.0.0.1/api/v1/campaigns?x=1" | "308 https://127.0.0.1/api/v1/campaigns?x=1") ;;
*) fail "GET $G_HTTP/api/v1/campaigns: expected a redirect to HTTPS, got '$redirect'" ;;
esac
echo "ok  GET $G_HTTP/ -> HTTPS"

# A client-side route of the web app gets its HTML shell (nginx falls back to index.html), but
# an /api/ path that no service claims stays a 404, never the app.
call GET /campaigns/e2e-deep-link 200
grep -q '<div id="root">' "$work/body" || fail "GET /campaigns/e2e-deep-link: not the web app"
echo "ok  GET /campaigns/e2e-deep-link -> web app"
call GET /api/v1/e2e-unknown 404
echo "ok  GET /api/v1/e2e-unknown -> 404"

# 2. Account (auth-company).
step "register and login"
email="e2e-$(date +%s)-$$@example.test"
password="E2e-$(openssl rand -hex 12)"
account=$(jq -n --arg e "$email" --arg p "$password" \
	'{email: $e, password: $p, companyName: "E2E Coffee", fullName: "E2E Tester"}')
call POST /api/v1/auth/register 201 -H 'Content-Type: application/json' -d "$account"
call POST /api/v1/auth/login 200 -H 'Content-Type: application/json' \
	-d "$(echo "$account" | jq '{email, password}')"
token=$(jq -r .accessToken "$work/body")
auth="Authorization: Bearer $token"

# 3. Logo (file-service, public route) and brand profile (auth-company checks the logo).
step "logo and brand profile"
python3 -I - "$work/logo.png" <<'EOF'
import struct, sys, zlib
def chunk(kind, data):
    return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
pixels = b"".join(b"\x00" + b"\xc0\x60\x20" * 16 for _ in range(16))
png = (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", 16, 16, 8, 2, 0, 0, 0))
       + chunk(b"IDAT", zlib.compress(pixels)) + chunk(b"IEND", b""))
open(sys.argv[1], "wb").write(png)
EOF
call POST "/api/v1/files/logos?filename=logo.png" 201 -H "$auth" -H 'Content-Type: image/png' \
	--data-binary "@$work/logo.png"
logo=$(jq -r .fileId "$work/body")
call PUT /api/v1/company/profile 200 -H "$auth" -H 'Content-Type: application/json' \
	-d "{\"name\":\"E2E Coffee\",\"logoFileId\":\"$logo\",\"colours\":[\"#C06020\"]}"

# 4. Campaign and brief (campaign-manager → file-service → analysis-worker → llm-api).
step "campaign and brief analysis"
call POST /api/v1/campaigns 201 -H "$auth" -H 'Content-Type: application/json' \
	-d '{"name":"E2E launch","channels":["LINKEDIN","INSTAGRAM","WEB"]}'
campaign=$(jq -r .campaignId "$work/body")
cat >"$work/brief.md" <<'EOF'
# Ember Roast launch

We are launching Ember Roast, a single-origin coffee from small farms in Colombia.
The goal is to reach young urban professionals who care about where their coffee comes from.
Key message: every bag is traceable to the farm and paid at a fair price.
The launch offer gives 20% off the first subscription.
EOF
call POST "/api/v1/campaigns/$campaign/brief" 202 -H "$auth" \
	-F "file=@$work/brief.md;type=text/markdown"
deadline=$(($(date +%s) + FLOW_TIMEOUT))
while :; do
	call GET "/api/v1/campaigns/$campaign/analysis" 200 -H "$auth"
	analysis=$(jq -r .status "$work/body")
	[ "$analysis" != ANALYSING ] && break
	[ "$(date +%s)" -lt "$deadline" ] || fail "analysis still ANALYSING after ${FLOW_TIMEOUT}s"
	sleep 2
done
[ "$analysis" = ANALYSED ] || fail "analysis ended $analysis"
echo "ok  analysis ANALYSED"

# 5. Generation job (campaign-manager → generation-worker → best-practices, auth, file-service,
#    then packaging).
step "generation job"
call POST "/api/v1/campaigns/$campaign/generate" 202 -H "$auth" \
	-H 'Content-Type: application/json' -H "Idempotency-Key: e2e-$campaign" -d '{"includeMedia":false}'
status_url=$(jq -r .statusUrl "$work/body")
deadline=$(($(date +%s) + FLOW_TIMEOUT))
while :; do
	call GET "$status_url" 200 -H "$auth"
	job=$(jq -r .status "$work/body")
	case $job in SUCCEEDED | PARTIALLY_SUCCEEDED | FAILED | CANCELLED) break ;; esac
	[ "$(date +%s)" -lt "$deadline" ] || fail "job still $job after ${FLOW_TIMEOUT}s"
	sleep 3
done
jq -r '.tasks[]? | "    \(.assetKind // .taskType): \(.status) \(.errorCode // "")"' "$work/body"
[ "$job" = SUCCEEDED ] || fail "job ended $job"
echo "ok  job SUCCEEDED"

# 6. Package: download link (campaign-manager → file-service), then the ZIP itself.
step "package download"
call GET "/api/v1/campaigns/$campaign/package" 200 -H "$auth"
url=$(jq -r .url "$work/body")
call GET "$url" 200
mv "$work/body" "$work/package.zip"
mkdir "$work/zip"
unzip -q "$work/package.zip" -d "$work/zip" || fail "the package is not a valid ZIP"
[ -f "$work/zip/manifest.json" ] || fail "manifest.json missing from the ZIP"
[ "$(jq -r .status "$work/zip/manifest.json")" = SUCCEEDED ] || fail "manifest status is not SUCCEEDED"
delivered=$(jq '.delivered | length' "$work/zip/manifest.json")
[ "$delivered" -gt 0 ] || fail "the manifest lists no delivered asset"
for path in $(jq -r '.delivered[].path' "$work/zip/manifest.json"); do
	[ -s "$work/zip/$path" ] || fail "$path is listed in the manifest but missing or empty"
	echo "ok  $path"
done

printf '\nPASS: %s assets delivered for campaign %s\n' "$delivered" "$campaign"
