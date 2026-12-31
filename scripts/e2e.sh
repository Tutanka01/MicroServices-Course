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
# In a terminal it shows colours and live progress while it waits; NO_COLOR=1 turns that off
# (CI logs get plain lines).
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

# --- Output ---------------------------------------------------------------------------------

if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
	tty=1
	C_RST=$(printf '\033[0m') C_BOLD=$(printf '\033[1m') C_DIM=$(printf '\033[2m')
	C_OK=$(printf '\033[32m') C_ERR=$(printf '\033[31m') C_STEP=$(printf '\033[36m')
	C_WARN=$(printf '\033[33m')
else
	tty='' C_RST='' C_BOLD='' C_DIM='' C_OK='' C_ERR='' C_STEP='' C_WARN=''
fi

TOTAL_STEPS=6
started=$(date +%s)
step_no=0 step_name='' step_start='' summary=''

# Closes the current step and adds it, with its duration, to the final summary.
end_step() {
	if [ -n "$step_start" ]; then
		summary="$summary$(printf '  %s✔%s %-30s %4ss' "$C_OK" "$C_RST" "$step_name" \
			$(($(date +%s) - step_start)))
"
		step_start=
	fi
}

step() {
	end_step
	step_no=$((step_no + 1)) step_name=$* step_start=$(date +%s)
	printf '\n%s[%d/%d] %s%s\n' "$C_BOLD$C_STEP" "$step_no" "$TOTAL_STEPS" "$*" "$C_RST"
}

ok() { printf '  %s✔%s %s\n' "$C_OK" "$C_RST" "$*"; }
info() { printf '  %s· %s%s\n' "$C_DIM" "$*" "$C_RST"; }

# One status line rewritten in place while waiting (terminal only).
live() {
	if [ -n "$tty" ]; then printf '\r\033[K  %s… %s%s' "$C_WARN" "$*" "$C_RST"; fi
}
live_clear() {
	if [ -n "$tty" ]; then printf '\r\033[K'; fi
}

fail() {
	live_clear
	printf '\n%s✘ FAIL%s %s\n' "$C_ERR$C_BOLD" "$C_RST" "$*" >&2
	if [ -n "$step_name" ]; then
		printf '  at step [%d/%d] %s, after %ss\n' "$step_no" "$TOTAL_STEPS" "$step_name" \
			$(($(date +%s) - started)) >&2
	fi
	printf '  %shint: docker compose ps -a; docker compose logs --tail 100 <service>%s\n' \
		"$C_DIM" "$C_RST" >&2
	exit 1
}

# call METHOD PATH EXPECTED_STATUS [curl args...]: body in $work/body, fails on another status.
call() {
	method=$1 path=$2 expected=$3
	shift 3
	status=$(curl -s --cacert "$CACERT" -o "$work/body" -w '%{http_code}' -X "$method" "$@" "$G$path") ||
		status=000
	if [ "$status" != "$expected" ]; then
		live_clear
		echo "$method $path: expected $expected, got $status" >&2
		head -c 500 "$work/body" >&2 || true
		echo >&2
		fail "$method $path"
	fi
}

printf '%sBrightfield end-to-end%s  %sgateway %s%s\n' "$C_BOLD" "$C_RST" "$C_DIM" "$G" "$C_RST"

# 1. Every public route answers (Traefik only routes to healthy containers).
step "stack up (up to ${READY_TIMEOUT}s)"
deadline=$(($(date +%s) + READY_TIMEOUT))
for route in "GET /api/v1/auth/login 405" "GET /api/v1/company/profile 401" \
	"GET /api/v1/guidelines/LINKEDIN 401" "GET /api/v1/campaigns 401" \
	"GET /api/v1/files/x/download 400" "GET / 200"; do
	# shellcheck disable=SC2086 # split on purpose: METHOD PATH STATUS
	set -- $route
	while :; do
		got=$(curl -s --cacert "$CACERT" -o /dev/null -w '%{http_code}' -X "$1" "$G$2") || true
		[ "$got" = "$3" ] && break
		left=$((deadline - $(date +%s)))
		[ "$left" -gt 0 ] || fail "$1 $2 never answered $3 (last: $got)"
		if [ "$got" = 000 ]; then
			live "$1 $2: no answer yet (is the stack up?) · ${left}s left"
		else
			live "$1 $2: got $got, waiting for $3 · ${left}s left"
		fi
		sleep 2
	done
	live_clear
	ok "$1 $2 → $3"
done

# HTTP only redirects to HTTPS, keeping the path (the gateway's own tests cover the rest).
redirect=$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' "$G_HTTP/api/v1/campaigns?x=1")
case $redirect in
"301 https://127.0.0.1/api/v1/campaigns?x=1" | "308 https://127.0.0.1/api/v1/campaigns?x=1") ;;
*) fail "GET $G_HTTP/api/v1/campaigns: expected a redirect to HTTPS, got '$redirect'" ;;
esac
ok "GET $G_HTTP/ → HTTPS"

# A client-side route of the web app gets its HTML shell (nginx falls back to index.html), but
# an /api/ path that no service claims stays a 404, never the app.
call GET /campaigns/e2e-deep-link 200
grep -q '<div id="root">' "$work/body" || fail "GET /campaigns/e2e-deep-link: not the web app"
ok "GET /campaigns/e2e-deep-link → web app"
call GET /api/v1/e2e-unknown 404
ok "GET /api/v1/e2e-unknown → 404"

# 2. Account (auth-company).
step "register and login"
email="e2e-$(date +%s)-$$@example.test"
password="E2e-$(openssl rand -hex 12)"
account=$(jq -n --arg e "$email" --arg p "$password" \
	'{email: $e, password: $p, companyName: "E2E Coffee", fullName: "E2E Tester"}')
call POST /api/v1/auth/register 201 -H 'Content-Type: application/json' -d "$account"
ok "POST /api/v1/auth/register → 201"
info "account $email"
call POST /api/v1/auth/login 200 -H 'Content-Type: application/json' \
	-d "$(echo "$account" | jq '{email, password}')"
token=$(jq -r .accessToken "$work/body")
auth="Authorization: Bearer $token"
ok "POST /api/v1/auth/login → 200 (JWT received)"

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
ok "POST /api/v1/files/logos → 201"
info "logo $logo"
call PUT /api/v1/company/profile 200 -H "$auth" -H 'Content-Type: application/json' \
	-d "{\"name\":\"E2E Coffee\",\"logoFileId\":\"$logo\",\"colours\":[\"#C06020\"]}"
ok "PUT /api/v1/company/profile → 200"

# 4. Campaign and brief (campaign-manager → file-service → analysis-worker → llm-api).
step "campaign and brief analysis"
call POST /api/v1/campaigns 201 -H "$auth" -H 'Content-Type: application/json' \
	-d '{"name":"E2E launch","channels":["LINKEDIN","INSTAGRAM","WEB"]}'
campaign=$(jq -r .campaignId "$work/body")
ok "POST /api/v1/campaigns → 201"
info "campaign $campaign (LINKEDIN, INSTAGRAM, WEB)"
# The same brief in every accepted format, and a PDF without any text (a scan).
python3 - "$work" <<'EOF'
import pathlib, sys, zipfile
work = pathlib.Path(sys.argv[1])
lines = [
    "We are launching Ember Roast, a single-origin coffee from small farms in Colombia.",
    "The goal is to reach young urban professionals who care about where their coffee comes from.",
    "Key message: every bag is traceable to the farm and paid at a fair price.",
    "The launch offer gives 20% off the first subscription.",
]
(work / "brief.md").write_text("# Ember Roast launch\n\n" + "\n".join(lines) + "\n")

def office(name, part, uri, tag, body):
    with zipfile.ZipFile(work / name, "w", zipfile.ZIP_DEFLATED) as z:
        z.writestr("[Content_Types].xml", "<Types/>")
        z.writestr(part, f'<{tag} xmlns:x="{uri}">{body}</{tag}>')

ooxml = "http://schemas.openxmlformats.org/"
text = "".join(f"<x:p><x:r><x:t>{line}</x:t></x:r></x:p>" for line in lines)
office("brief.docx", "word/document.xml", ooxml + "wordprocessingml/2006/main", "x:document",
       f"<x:body>{text}</x:body>")
office("brief.pptx", "ppt/slides/slide1.xml", ooxml + "drawingml/2006/main", "x:sld", text)

def pdf(name, stream):
    objects = [
        b"<</Type/Catalog/Pages 2 0 R>>",
        b"<</Type/Pages/Kids[3 0 R]/Count 1>>",
        b"<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]/Contents 4 0 R"
        b"/Resources<</Font<</F1 5 0 R>>>>>>",
        b"<</Length %d>>stream\n%s\nendstream" % (len(stream), stream),
        b"<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>",
    ]
    out, offsets = b"%PDF-1.4\n", []
    for number, body in enumerate(objects, 1):
        offsets.append(len(out))
        out += b"%d 0 obj%s\nendobj\n" % (number, body)
    xref = b"".join(b"%010d 00000 n \n" % offset for offset in offsets)
    out += b"xref\n0 6\n0000000000 65535 f \n%strailer<</Size 6/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n" % (
        xref, len(out))
    (work / name).write_bytes(out)

pdf("brief.pdf", b"BT /F1 9 Tf 40 700 Td 14 TL " + b" ".join(b"(%s) '" % l.encode() for l in lines) + b" ET")
pdf("scan.pdf", b"0.8 g 40 40 500 700 re f")
EOF

# analyse FILE TYPE RESULT: uploads a brief (it replaces the previous one) and waits for the end
# of its analysis; the answer is left in $work/body.
analyse() {
	file=$1 type=$2 result=$3 # not `expected`: call() sets that one
	call POST "/api/v1/campaigns/$campaign/brief" 202 -H "$auth" -F "file=@$work/$file;type=$type"
	flow_start=$(date +%s)
	deadline=$((flow_start + FLOW_TIMEOUT))
	while :; do
		call GET "/api/v1/campaigns/$campaign/analysis" 200 -H "$auth"
		analysis=$(jq -r .status "$work/body")
		[ "$analysis" != ANALYSING ] && break
		[ "$(date +%s)" -lt "$deadline" ] || fail "$file: still ANALYSING after ${FLOW_TIMEOUT}s"
		live "$file: $analysis · $(($(date +%s) - flow_start))s"
		sleep 1
	done
	live_clear
	[ "$analysis" = "$result" ] || fail "$file: analysis ended $analysis, expected $result"
}

# A brief nobody can read fails at once, with a reason for the user.
analyse scan.pdf application/pdf FAILED
reason=$(jq -r '.error // ""' "$work/body")
[ -n "$reason" ] || fail "scan.pdf: the failed analysis gives no reason"
ok "scan.pdf refused: $reason"

office=application/vnd.openxmlformats-officedocument
for brief in "brief.md text/markdown" "brief.pdf application/pdf" \
	"brief.pptx $office.presentationml.presentation" \
	"brief.docx $office.wordprocessingml.document"; do
	# shellcheck disable=SC2086 # split on purpose: FILE TYPE
	analyse $brief ANALYSED
	for words in "launching Ember Roast" "traceable to the farm"; do
		jq -e --arg words "$words" '.summary | tostring | contains($words)' "$work/body" >/dev/null ||
			fail "${brief%% *}: the analysis does not contain \"$words\""
	done
	ok "${brief%% *} → ANALYSED, with the text of the brief"
done

# 5. Generation job (campaign-manager → generation-worker → best-practices, auth, file-service;
#    media-worker → file-service for the images; then packaging).
step "generation job (texts and images)"
call POST "/api/v1/campaigns/$campaign/generate" 202 -H "$auth" \
	-H 'Content-Type: application/json' -H "Idempotency-Key: e2e-$campaign" -d '{"includeMedia":true}'
status_url=$(jq -r .statusUrl "$work/body")
ok "POST .../generate → 202"
info "job $status_url"
flow_start=$(date +%s)
deadline=$((flow_start + FLOW_TIMEOUT))
previous=
while :; do
	call GET "$status_url" 200 -H "$auth"
	job=$(jq -r .status "$work/body")
	if [ "$job" != "$previous" ]; then
		live_clear
		info "job $job ($(($(date +%s) - flow_start))s)"
		previous=$job
	fi
	case $job in SUCCEEDED | PARTIALLY_SUCCEEDED | FAILED | CANCELLED) break ;; esac
	[ "$(date +%s)" -lt "$deadline" ] || fail "job still $job after ${FLOW_TIMEOUT}s"
	progress=$(jq -r '"\([.tasks[]? | select(.status == "SUCCEEDED")] | length)/\(.tasks // [] | length)"' \
		"$work/body")
	live "job $job · tasks done $progress · $(($(date +%s) - flow_start))s"
	sleep 3
done
live_clear
jq -r '.tasks[]? | "\(.assetKind // .taskType) \(.status) \(.errorCode // "")"' "$work/body" |
	while read -r kind task_status error; do
		if [ "$task_status" = SUCCEEDED ]; then
			printf '    %s✔%s %-18s %s%s%s\n' "$C_OK" "$C_RST" "$kind" "$C_DIM" "$task_status" "$C_RST"
		else
			printf '    %s✘%s %-18s %s%s %s%s\n' "$C_ERR" "$C_RST" "$kind" "$C_ERR" "$task_status" \
				"$error" "$C_RST"
		fi
	done
[ "$job" = SUCCEEDED ] || fail "job ended $job"
ok "job SUCCEEDED in $(($(date +%s) - flow_start))s"

# 6. Package: download link (campaign-manager → file-service), then the ZIP itself.
step "package download"
call GET "/api/v1/campaigns/$campaign/package" 200 -H "$auth"
url=$(jq -r .url "$work/body")
ok "GET .../package → 200 (signed link)"
call GET "$url" 200
mv "$work/body" "$work/package.zip"
mkdir "$work/zip"
unzip -q "$work/package.zip" -d "$work/zip" || fail "the package is not a valid ZIP"
ok "ZIP downloaded ($(wc -c <"$work/package.zip" | tr -d ' ') bytes)"
[ -f "$work/zip/manifest.json" ] || fail "manifest.json missing from the ZIP"
[ "$(jq -r .status "$work/zip/manifest.json")" = SUCCEEDED ] || fail "manifest status is not SUCCEEDED"
delivered=$(jq '.delivered | length' "$work/zip/manifest.json")
[ "$delivered" -gt 0 ] || fail "the manifest lists no delivered asset"
images=0
for path in $(jq -r '.delivered[].path' "$work/zip/manifest.json"); do
	[ -s "$work/zip/$path" ] || fail "$path is listed in the manifest but missing or empty"
	size=$(wc -c <"$work/zip/$path" | tr -d ' ')
	case $path in
	*.png)
		[ "$(od -An -tx1 -N8 "$work/zip/$path" | tr -d ' \n')" = 89504e470d0a1a0a ] ||
			fail "$path is not a PNG image"
		images=$((images + 1)) preview="PNG image"
		;;
	*) preview=$(sed -n '/[^[:space:]]/{p;q;}' "$work/zip/$path" | cut -c1-60) ;;
	esac
	printf '    %s✔%s %-28s %6s B  %s%s%s\n' "$C_OK" "$C_RST" "$path" "$size" "$C_DIM" "$preview" "$C_RST"
done
[ "$images" -eq 3 ] || fail "expected one image per channel (3), got $images"
end_step

# --- Summary --------------------------------------------------------------------------------
line='────────────────────────────────────────────────────'
printf '\n%s%s%s\n' "$C_DIM" "$line" "$C_RST"
printf '%s' "$summary"
printf '%s%s%s\n' "$C_DIM" "$line" "$C_RST"
printf '%s PASS %s %s assets delivered for %s in %ss\n' "$C_BOLD$C_OK" "$C_RST" "$delivered" \
	"$campaign" $(($(date +%s) - started))
