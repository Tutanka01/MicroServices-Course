# API Gateway

Part of the **Brightfield** platform (see the Software Architecture Document, ADR-04).

Traefik v3.6 is the only public entry point of the platform. It is responsible for:

1. **HTTPS**: terminates TLS and redirects every HTTP request to HTTPS.
2. **Routing and load balancing**: path rules, round robin across the replicas found by the Docker provider (Table 11).
3. **Protection**: 30 s request timeout and a rate limit of 20 requests/s per user, burst 40 (Table 13).
4. **Observability**: Prometheus metrics, JSON logs and `X-Correlation-ID` (Table 14).

> Status: in progress. HTTPS, routing, limits and observability work; the service for the team's compose file comes next.

## Requirements

- Python 3.11+ (CI uses 3.12), for tests and linters only
- [gitleaks](https://github.com/gitleaks/gitleaks) v8 (optional locally, always run in CI)
- `make` (Linux/macOS/CI). On Windows, use `scripts\check.ps1` instead.
- Docker and `openssl`, for the image and the integration tests only
- Go 1.22+, for the tests of the correlation-id plugin only (optional locally, always run in CI)

## Usage

Windows PowerShell:

```powershell
cd api-gateway
python -m venv .venv
.\.venv\Scripts\Activate.ps1
pip install -r requirements-dev.txt
.\scripts\check.ps1
```

Linux/macOS:

```sh
cd api-gateway
python -m venv .venv && . .venv/bin/activate
make install
make check
```

## Development

| Command | Windows equivalent | What it does |
|---|---|---|
| `make check` | `.\scripts\check.ps1` | All checks required before a commit: `fmt-check`, `lint`, `test`, `secrets` |
| `make test` | `python -m pytest` | Tests |
| `make lint` | `python -m ruff check .` and `python -m yamllint --strict .` | Python and YAML lint |
| `make fmt` | `python -m ruff format .` | Format the Python code |
| `make secrets` | `gitleaks dir --config .gitleaks.toml --redact --no-banner .` | Secret scan of this folder |
| `make cert` | `sh scripts/gen-dev-cert.sh` (Git Bash) | Self-signed certificate for `localhost` in `certs/` |
| `make integration` | see below | Builds the image and tests it against fake backends (needs Docker) |
| `make plugin` | part of `.\scripts\check.ps1` when Go is installed | `gofmt`, `go vet` and `go test` of the correlation-id plugin |

CI runs the same checks on every push that touches this folder (`.github/workflows/api-gateway.yml`), plus the integration tests and the plugin tests.

### HTTPS and the image

The image is `traefik:v3.6` with `traefik/` and the plugin in `plugins/` copied in. It holds no certificate: mount one read-only on `/certs` (`tls.crt`, `tls.key`).
For local runs, `make cert` writes a self-signed one, valid 30 days. Never use it in production.

```sh
docker build -t api-gateway .
```

Port 80 answers every request with a permanent redirect to HTTPS. Port 443 accepts TLS 1.2 and 1.3 only and adds HSTS, `nosniff`, `X-Frame-Options: DENY` and a referrer policy to every routed answer.

### Integration tests

`tests/integration/compose.yml` starts the image on `127.0.0.1:18080` and `127.0.0.1:18443` with `traefik/whoami` containers as fake services: one on `/api/v1/test`, one with the per-user limit and the body limit on `/api/v1/limited`, two replicas of one service on `/api/v1/replicas`, and one without labels.
The metrics entrypoint is published on `127.0.0.1:18082` for the tests only, and the access log test reads `docker compose logs`.
The timeout test waits 30 s.
The tests are skipped unless `GATEWAY_IT=1`. On Windows (Git Bash, Docker Desktop running):

```sh
sh scripts/gen-dev-cert.sh
docker compose -f tests/integration/compose.yml up -d --build --wait
GATEWAY_IT=1 python -m pytest tests/integration
docker compose -f tests/integration/compose.yml down
```

### Routing a service

A service is routed by its own Docker labels. It must be on the network named exactly `backend` (in compose, give the network `name: backend`) and set:

```yaml
labels:
  traefik.enable: "true"
  traefik.http.routers.<service>.rule: PathPrefix(`/api/v1/<prefix>`)
  # Only if every route of the service needs a token (see "Protection"):
  traefik.http.routers.<service>.middlewares: rate-limit-user@file
  traefik.http.services.<service>.loadbalancer.server.port: "8080"
  traefik.http.services.<service>.loadbalancer.healthcheck.path: /health/ready
```

- Do not set `traefik.http.routers.<service>.entrypoints`: routers without it are served on HTTPS only, and a router on `web` is never reached because port 80 only redirects.
- The prefix is not stripped: the service receives the full path (`/api/v1/campaigns/...`).
- Replicas of a service share its labels. Traefik balances them round robin and stops sending traffic to a replica whose health check fails, or whose Docker `HEALTHCHECK` is not healthy.

Public routes (SAD Table 11):

| Prefix | Service |
|---|---|
| `/api/v1/auth`, `/api/v1/company` | auth-company |
| `/api/v1/campaigns` | campaign-manager |
| `/api/v1/files` | file-service |
| `/api/v1/guidelines`, `/api/v1/admin` | best-practices |
| `/` | frontend |

When several rules match, Traefik uses the longest one, so `/` only gets what no service claims. The frontend rule should be ``PathPrefix(`/`) && !PathPrefix(`/api/`)``, so an unknown API path answers 404 and not the web app.
`/internal/*`, `/health/*` and `/metrics` are never routed.

### Protection (SAD Table 13)

| What | Where | Value | Answer |
|---|---|---|---|
| Timeout | every service (`serversTransport`) | 30 s until the service starts answering | 504 |
| Upload time | `websecure` (`readTimeout`) | 300 s to receive the whole request | connection closed |
| Rate limit per IP | every route (`rate-limit-ip`) | 100 requests/s, burst 200 | 429 with `Retry-After` |
| Rate limit per user | routers that add `rate-limit-user` | 20 requests/s, burst 40, per `Authorization` header | 429 with `Retry-After` |
| Body size | routers that add `body-limit` (campaign-manager) | 21 MiB: a 20 MiB brief plus multipart overhead | 413 |

The per-user limit is only for routers where every request carries a token: without the header, all requests would share one bucket.
Traefik does not validate the token, so the per-IP limit is the floor for everyone.
`body-limit` buffers the response too, so it is not used on routes that serve downloads.

### Observability (SAD Table 14)

- **Correlation ID:** the `correlation-id` middleware runs first on every route. It keeps a valid `X-Correlation-ID` sent by the client (1 to 64 letters, digits, `-` or `_`, the Campaign Manager's rule) and replaces anything else with a new UUID v4, so the services always receive exactly one. The services echo it in their answers. The answers the gateway writes itself (429, 413, 504) do not carry it, but their access log line does.
  It is a local plugin (`plugins/correlationid`, Go standard library only), run by Traefik's Yaegi interpreter: nothing is downloaded when the gateway starts.
- **Access log:** one JSON line per request on stdout, with method, path, status, duration, router and service. Request headers are dropped except `X-Correlation-Id` and `User-Agent`, so the `Authorization` token is never logged. To follow a request, search both the gateway and the service logs for its ID.
  Known gap: `RequestPath` includes the query string, and Traefik cannot drop only the query. File download links carry their download token in `?token=` (valid 15 minutes, one file), so it appears in the access log.
- **Metrics:** Prometheus format on `:8082/metrics`, on the internal `metrics` entrypoint, never published. Requests, status codes and durations per entrypoint, router and service (`traefik_service_requests_total`, `traefik_service_request_duration_seconds`, ...).

## Project layout

```
Dockerfile      the gateway image (configuration and plugin, no certificates)
traefik/
  traefik.yml   static configuration: entrypoints, providers, ping, metrics, logs, plugins
                (needs a restart)
  dynamic/      dynamic configuration, reloaded on change: tls.yml, middlewares.yml
plugins/
  correlationid/ the correlation-id middleware (Go, run by Yaegi) and its tests
tests/          tests of the configuration and the image
  integration/  the image in front of fake backends (compose.yml, GATEWAY_IT=1)
scripts/        developer scripts (check.ps1, gen-dev-cert.sh)
```

Entrypoints: `web` (:80, redirect only), `websecure` (:443, the default for every router) and `metrics` (:8082, internal: ping and Prometheus, never published).
Only containers with the label `traefik.enable=true` are routed, through the `backend` network.

## Conventions

- Code, comments, docs and commit messages are in English. Commits use Conventional Commits with the scope `api-gateway`.
- Never commit secrets, certificates or private keys. `.env` files and `certs/` are git-ignored.
