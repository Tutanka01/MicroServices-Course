# File Service

The File Service is the **only** Brightfield component that touches the object storage
(MinIO), as decided in the Software Architecture Document (ADR-06). It:

- stores campaign briefs, generated assets, campaign packages and company logos,
  one prefix per company, encrypted at rest (SSE-S3);
- streams files back to internal services (analysis, generation and media workers);
- serves personal download links that expire after 15 minutes (FR12, BR8);
- deletes files for compensation, retention (30 days) and company closure (BR8).

> Status: early development. The HTTP server skeleton runs (`/health/live`); the file
> endpoints come next.

## Requirements

- Go 1.27
- golangci-lint v2, gitleaks (for `make check`)

## Commands

```bash
make help     # list the targets
make build    # build bin/file-service
make test     # unit tests with the race detector
make check    # fmt, vet, lint, tests, secret scan: run it before every commit
```

## Configuration

Everything comes from `FS_*` environment variables. `.env.example` lists all of them with
their defaults; copy it to `.env` (git-ignored) and fill the required values:
`FS_MINIO_ACCESS_KEY`, `FS_MINIO_SECRET_KEY` and `FS_DOWNLOAD_TOKEN_SECRET` (at least 32 bytes:
`openssl rand -base64 48`). `FS_JWT_PUBLIC_KEY_PATH` is also required; its example value is
`/run/keys/jwt_public.pem`, the path where docker compose mounts the shared auth public key
read-only. Change it when you run outside compose.

The service refuses to start, with a message naming each bad variable, when a value is
missing or invalid (unknown log level, short secret, `FS_PENDING_TIMEOUT` not above the
60 s upload deadline, non-positive duration or size…). Secret values are never printed.

## Run locally

```bash
set -a; . ./.env; set +a        # export the variables of .env
make run                        # build, then start on FS_HTTP_ADDR (default :8080)
curl -i localhost:8080/health/live
```

Logs are JSON lines on stdout. `Ctrl-C` (or `SIGTERM`) stops accepting connections and
waits up to 25 s for in-flight requests.

## Layout

```
cmd/file-service/         entry point (run, version)
internal/buildinfo/       version metadata injected at build time
internal/config/          env loading, validation, Secret type
internal/domain/          file kinds, rules, identifiers, content sniffing
internal/httpapi/         router, middlewares, JSON error envelope, server settings
internal/observability/   JSON logging (slog)
```

## Conventions

- Code, comments, docs and commit messages are in English. Commits use Conventional Commits
  with the scope `file-service`.
- Never commit secrets. `.env` files are git-ignored.
