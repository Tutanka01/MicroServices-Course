# API Gateway

Part of the **Brightfield** platform (see the Software Architecture Document, ADR-04).

Traefik v3.6 is the only public entry point of the platform. It is responsible for:

1. **HTTPS**: terminates TLS and redirects every HTTP request to HTTPS.
2. **Routing and load balancing**: path rules, round robin across the replicas found by the Docker provider (Table 11).
3. **Protection**: 30 s request timeout and a rate limit of 20 requests/s per user, burst 40 (Table 13).
4. **Observability**: Prometheus metrics, JSON logs and `X-Correlation-ID` (Table 14).

> Status: in progress. The static configuration exists; routes, TLS and the image come next.

## Requirements

- Python 3.11+ (CI uses 3.12), for tests and linters only
- [gitleaks](https://github.com/gitleaks/gitleaks) v8 (optional locally, always run in CI)
- `make` (Linux/macOS/CI). On Windows, use `scripts\check.ps1` instead.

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

CI runs the same checks on every push that touches this folder (`.github/workflows/api-gateway.yml`).

## Project layout

```
traefik/
  traefik.yml   static configuration: entrypoints, providers, ping, logs (needs a restart)
  dynamic/      dynamic configuration, reloaded on change (TLS options, middlewares)
tests/          tests of the configuration
scripts/        developer scripts (check.ps1)
```

Entrypoints: `web` (:80), `websecure` (:443) and `metrics` (:8082, internal: ping and Prometheus, never published).
Only containers with the label `traefik.enable=true` are routed, through the `backend` network.

## Conventions

- Code, comments, docs and commit messages are in English. Commits use Conventional Commits with the scope `api-gateway`.
- Never commit secrets, certificates or private keys. `.env` files and `certs/` are git-ignored.
