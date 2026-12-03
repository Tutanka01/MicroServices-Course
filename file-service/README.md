# File Service

The File Service is the **only** Brightfield component that touches the object storage
(MinIO), as decided in the Software Architecture Document (ADR-06). It:

- stores campaign briefs, generated assets, campaign packages and company logos,
  one prefix per company, encrypted at rest (SSE-S3);
- streams files back to internal services (analysis, generation and media workers);
- serves personal download links that expire after 15 minutes (FR12, BR8);
- deletes files for compensation, retention (30 days) and company closure (BR8).

Contract: [`docs/openapi.yaml`](docs/openapi.yaml). Design notes, with what each caller must
do: [`docs/design.md`](docs/design.md).

## Endpoints

| Route | Who calls it | What it does |
|---|---|---|
| `POST /internal/v1/files` | campaign-manager, workers | store a file (raw body, metadata in the query string); idempotent on `(companyId, taskId, run, kind)` |
| `GET /internal/v1/files/{fileId}` | auth-company, workers | metadata of a file |
| `GET /internal/v1/files/{fileId}/content` | workers | bytes of a file (`Range`, `HEAD`) |
| `POST /internal/v1/files/{fileId}/download-links` | campaign-manager | personal download link, valid 15 minutes |
| `DELETE /internal/v1/files` | campaign-manager | delete the files of a task run (compensation) or of a campaign |
| `DELETE /internal/v1/companies/{companyId}/files` | auth-company | delete every file of a closed company |
| `GET /api/v1/files/{fileId}/download` | browser, through the gateway | download with a link token or the user JWT |
| `POST /api/v1/files/logos` | browser, through the gateway | upload a company logo with the user JWT |
| `GET /health/live`, `/health/ready`, `/metrics` | Docker, Prometheus | probes and metrics |

`/internal/*` has no authentication in the MVP (team decision): it trusts the backend network,
and refuses any request that came through the gateway. The gateway must route
`PathPrefix(/api/v1/files)` only.

A file of another company, a file being uploaded and a deleted file all answer
`404 RESOURCE_NOT_FOUND`: a caller cannot tell them apart.

## Requirements

- Go 1.27
- golangci-lint v2, gitleaks (for `make check`)
- Docker with compose (dev stack, integration tests, smoke test)

## Commands

```bash
make help              # list the targets
make check             # fmt, vet, lint, unit tests, secret scan: run it before every commit
make dev-up            # MinIO with its bucket, encryption and service user
make test-integration  # tests against that MinIO (encryption at rest, least privilege)
make run-dev           # the service on the host, against that MinIO
make dev-service       # two replicas in containers behind a Traefik gateway
scripts/smoke.sh       # end-to-end checks on those containers (add --kill for R3)
make dev-down          # stop everything (dev-clean also deletes the volumes)
```

## Run it

### On the host

```bash
make dev-up     # once: MinIO on 127.0.0.1:9000
make run-dev    # builds, then serves on :8080 (FS_HTTP_ADDR=127.0.0.1:18080 make run-dev to change)
curl -i localhost:8080/health/ready
```

`make run-dev` reads the dev secrets itself (`deploy/minio/dev.env`, generated and git-ignored,
never printed) and generates a local key pair under `data/dev/` that stands in for the auth
service. Data goes to `data/file.db`.

### In containers

```bash
make dev-service        # MinIO + two replicas + gateway on http://127.0.0.1:8088
scripts/smoke.sh --kill # upload, link, download, 401/403/404 matrix, compensation, restart
```

The two replicas share the SQLite file on a volume and are also published on
`127.0.0.1:18081` and `18082` for the internal routes (dev only). The image is a static
binary on distroless, running as a non-root user with a read-only root file system; its
`HEALTHCHECK` calls `file-service healthcheck`, which probes `/health/ready`.

For the team stack, [`deploy/compose.file-service.yml`](deploy/compose.file-service.yml)
holds the service, MinIO and its one-shot setup, with the Traefik labels.

## Configuration

Everything comes from `FS_*` environment variables. `.env.example` lists all of them with
their defaults. Required: `FS_MINIO_ACCESS_KEY`, `FS_MINIO_SECRET_KEY`,
`FS_DOWNLOAD_TOKEN_SECRET` (at least 32 bytes: `openssl rand -base64 48`) and
`FS_JWT_PUBLIC_KEY_PATH`, the PEM public key of the auth service (the compose files mount it
at `/run/keys/jwt_public.pem`).

| Variable | Default | Demo | Meaning |
|---|---|---|---|
| `FS_RETENTION` | `720h` | `12h` | lifetime of briefs, assets and packages (BR8); logos are kept |
| `FS_JANITOR_INTERVAL` | `1h` | `1m` | time between two cleanup runs |
| `FS_PENDING_TIMEOUT` | `15m` | `2m` | age after which an unfinished upload is abandoned (must stay above 60 s) |
| `FS_DOWNLOAD_LINK_TTL` | `15m` | `15m` | validity of a download link |
| `FS_MAX_BRIEF_BYTES` / `_ASSET_` / `_PACKAGE_` / `_LOGO_` | 20 / 100 / 200 / 2 MiB | | size limit per kind |

The service refuses to start, with a message naming each bad variable, when a value is
missing or invalid, or when the public key cannot be read. Secret values are never printed.

## Operations

Logs are JSON lines on stdout: `timestamp`, `level`, `service`, `msg`, `correlationId`, plus
`event`, `companyId`, `fileId`, `taskId`, `userId` where they apply. They never contain a
token, a query string, a client file name or file content. Useful events: `file_stored`,
`file_upload_replayed`, `upload_taken_over`, `download_link_created`, `file_downloaded`,
`files_deleted`, `janitor_run`, `invalid_token`, `insufficient_role`,
`internal_route_forwarded`, `missing_object`, `download_broken`.

Metrics (`/metrics`, never labelled by company, file or user):

| Metric | Use |
|---|---|
| `fs_http_requests_total{route,method,status}`, `fs_http_request_duration_seconds{route}` | traffic, errors, latency |
| `fs_bytes_uploaded_total{kind}`, `fs_bytes_downloaded_total{kind}` | volume |
| `fs_files_deleted_total{reason}` | compensation, campaign, retention, company closure, abandoned uploads |
| `fs_storage_errors_total{op}` | MinIO unavailable |
| `fs_security_events_total{type}` | refused tokens and roles, internal routes reached through a proxy, downloads of files that are not there |
| `fs_janitor_runs_total{result}` | `ok`, `partial` (objects not removed yet), `error` (database) |

Status 499 in the logs and metrics is a request cancelled by its client; nobody received it.

### When something goes wrong

| Symptom | Likely cause | What to do |
|---|---|---|
| `/health/ready` is 503, replica unhealthy | MinIO or the database volume unreachable; the log line `dependency unavailable` names which | restore the dependency; the replica becomes ready by itself |
| uploads answer 503 | MinIO down (`fs_storage_errors_total{op="put"}` grows) or uploads slower than 60 s | callers retry; nothing was stored |
| uploads answer 409 for minutes | an uploader crashed while holding the same `(taskId, run)` | nothing: the key is taken over after `FS_PENDING_TIMEOUT` |
| `fs_janitor_runs_total{result="partial"}` grows | objects cannot be removed (MinIO down or policy changed) | restore MinIO; deleted files are already invisible and are purged at the next run |
| every download answers 401 | wrong public key mounted, or clocks apart | check `FS_JWT_PUBLIC_KEY_PATH` against the auth service key |
| the service does not start | the log says which variable or file is wrong | fix the configuration |

`SIGTERM` makes `/health/ready` answer 503, stops accepting connections and waits up to 25 s
for transfers in flight. An upload cut by a stop or a crash leaves nothing visible: its row is
cleaned by the janitor and the caller can send the same file again.

## Layout

```
cmd/file-service/         entry point (run, healthcheck, version)
internal/buildinfo/       version metadata injected at build time
internal/config/          env loading, validation, Secret type
internal/domain/          file kinds, rules, identifiers, content sniffing, error codes
internal/store/           SQLite metadata (one row per file) and migrations
internal/storage/         object storage interface, MinIO adapter, in-memory fake
internal/auth/            user JWT verification (RS256), download tokens (HS256)
internal/files/           use cases: upload, describe, open, delete, purge
internal/janitor/         retention, abandoned uploads, pending deletions
internal/httpapi/         routes, middlewares, JSON error envelope, health
internal/observability/   JSON logging (slog), Prometheus metrics
deploy/                   MinIO setup, dev keys, compose snippet for the team stack
scripts/smoke.sh          end-to-end checks on the containers
```

## Conventions

- Code, comments, docs and commit messages are in English. Commits use Conventional Commits
  with the scope `file-service`.
- Never commit secrets. `.env` files, `deploy/minio/dev.env` and `data/` are git-ignored.
