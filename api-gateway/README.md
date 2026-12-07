# API Gateway

Part of the **Brightfield** platform (see the Software Architecture Document, ADR-04).

Traefik v3.6 is the only public entry point of the platform. It is responsible for:

1. **HTTPS**: terminates TLS and redirects every HTTP request to HTTPS.
2. **Routing and load balancing**: path rules, round robin across the replicas found by the Docker provider (Table 11).
3. **Protection**: 30 s request timeout and a rate limit of 20 requests/s per user, burst 40 (Table 13).
4. **Observability**: Prometheus metrics, JSON logs and `X-Correlation-ID` (Table 14).

> Status: in progress. HTTPS, the image and the integration tests exist; routes, limits and metrics come next.

## Requirements

- Python 3.11+ (CI uses 3.12), for tests and linters only
- [gitleaks](https://github.com/gitleaks/gitleaks) v8 (optional locally, always run in CI)
- `make` (Linux/macOS/CI). On Windows, use `scripts\check.ps1` instead.
- Docker and `openssl`, for the image and the integration tests only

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

CI runs the same checks on every push that touches this folder (`.github/workflows/api-gateway.yml`), and a second job runs the integration tests.

### HTTPS and the image

The image is `traefik:v3.6` with `traefik/` copied in. It holds no certificate: mount one read-only on `/certs` (`tls.crt`, `tls.key`).
For local runs, `make cert` writes a self-signed one, valid 30 days. Never use it in production.

```sh
docker build -t api-gateway .
```

Port 80 answers every request with a permanent redirect to HTTPS. Port 443 accepts TLS 1.2 and 1.3 only and adds HSTS, `nosniff`, `X-Frame-Options: DENY` and a referrer policy to every routed answer.

### Integration tests

`tests/integration/compose.yml` starts the image on `127.0.0.1:18080` and `127.0.0.1:18443` with two `traefik/whoami` containers: one routed on `/api/v1/test`, one without labels.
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
  traefik.http.services.<service>.loadbalancer.server.port: "<port>"
```

Do not set `traefik.http.routers.<service>.entrypoints`: routers without it are served on HTTPS only, and a router on `web` is never reached because port 80 only redirects.

## Project layout

```
Dockerfile      the gateway image (configuration only, no certificates)
traefik/
  traefik.yml   static configuration: entrypoints, providers, ping, logs (needs a restart)
  dynamic/      dynamic configuration, reloaded on change: tls.yml, middlewares.yml
tests/          tests of the configuration and the image
  integration/  the image in front of fake backends (compose.yml, GATEWAY_IT=1)
scripts/        developer scripts (check.ps1, gen-dev-cert.sh)
```

Entrypoints: `web` (:80, redirect only), `websecure` (:443, the default for every router) and `metrics` (:8082, internal: ping and Prometheus, never published).
Only containers with the label `traefik.enable=true` are routed, through the `backend` network.

## Conventions

- Code, comments, docs and commit messages are in English. Commits use Conventional Commits with the scope `api-gateway`.
- Never commit secrets, certificates or private keys. `.env` files and `certs/` are git-ignored.
