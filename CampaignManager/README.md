# Campaign Manager

Part of the **Brightfield** platform (see the Software Architecture Document).

The Campaign Manager is the single source of truth for campaigns, briefs and generation jobs. It:

1. **Manages campaigns (FR2, FR5)**: creates and lists campaigns and their target channels.
2. **Receives briefs (FR4)**: validates the file, streams it to the File Service and publishes the analysis task on `campaign.analysis`.
3. **Runs generation jobs (FR10)**: checks the preconditions (BR3), pins the brand profile and guideline versions (BR5), applies the fair-use limits (BR6), publishes one task per asset on `campaign.generation` and `campaign.media`, and consumes `campaign.results`.
4. **Closes jobs (BR7)**: requests packaging on `campaign.package`, sets the final status and returns a short-lived download link (BR8).

## API

The contract is [`docs/openapi.yaml`](docs/openapi.yaml). With the service running, the same contract is served at http://localhost:8080/docs.

Every route under `/api/v1` needs a `Bearer` token from the Auth service with the `marketing_user` role. The company always comes from the token, so a campaign of another company answers 404.

| Method | Path | What it does |
|---|---|---|
| `POST` | `/api/v1/campaigns` | Create a campaign with its channels |
| `GET` | `/api/v1/campaigns` | List the campaigns of the company (`page`, `pageSize`), each with its `latestJob` |
| `GET` | `/api/v1/campaigns/{id}` | Get a campaign and its `latestJob` |
| `POST` | `/api/v1/campaigns/{id}/brief` | Upload the brief (multipart field `file`, up to 20 MB, 60 per hour) |
| `GET` | `/api/v1/campaigns/{id}/analysis` | Analysis of the latest brief |
| `POST` | `/api/v1/campaigns/{id}/generate` | Start a generation job (`Idempotency-Key` header required) |
| `GET` | `/api/v1/campaigns/{id}/jobs` | The latest 50 jobs of the campaign, newest first, without tasks |
| `GET` | `/api/v1/campaigns/{id}/jobs/{jobId}` | Job status and its tasks; a succeeded task lists its `outputs` (download them with `GET /api/v1/files/{fileId}/download`) |
| `POST` | `/api/v1/campaigns/{id}/retry` | Retry the failed assets of a finished job |
| `GET` | `/api/v1/campaigns/{id}/package` | Download link of the package, valid 15 minutes |

Errors always have the same body, and 429 and 503 answers carry a `Retry-After` header:

```json
{"error": {"code": "RESOURCE_NOT_FOUND", "message": "Campaign not found."}, "correlationId": "..."}
```

Operations routes, never routed by the gateway: `GET /health/live`, `GET /health/ready` (database and RabbitMQ) and `GET /metrics` (Prometheus).

After changing a route or a model, export the contract again. `tests/test_openapi.py` fails until you do:

```sh
python scripts/export_openapi.py
```

## Run it locally

Requirements: Python 3.11+ (Docker uses 3.12). [gitleaks](https://github.com/gitleaks/gitleaks) v8 is optional locally; CI always runs it.

Windows PowerShell:

```powershell
cd CampaignManager
python -m venv .venv
.\.venv\Scripts\Activate.ps1
pip install -r requirements-dev.txt
Copy-Item .env.example .env
uvicorn app.main:app --reload --port 8080
```

Linux/macOS:

```sh
cd CampaignManager
python -m venv .venv && . .venv/bin/activate
make install
cp .env.example .env
make run
```

Then edit `.env`:

- `JWT_PUBLIC_KEY_PATH`: the public key of the Auth service. Without it every `/api/v1` call answers 401.
- `RABBITMQ_URL`: `amqp://campaign-manager:<password>@localhost:5672/` with the broker of `message-broker/`. Leave it empty to start the API without messaging: brief uploads then answer 503 and new jobs stay `QUEUED`.
- The other services (`AUTH_BASE_URL`, `FILES_BASE_URL`, `GUIDELINES_BASE_URL`) are only called when a brief is uploaded, a job is created or a package is downloaded.

The SQLite database is created on start (`data/campaign.db` by default).

## Configuration

Every setting is an environment variable (or a line in `.env`). `.env.example` lists them all with their defaults.

| Variable | Default | What it does |
|---|---|---|
| `DATABASE_URL` | `sqlite+aiosqlite:///./data/campaign.db` | campaign_db (SQLite, WAL mode) |
| `RABBITMQ_URL` | `amqp://localhost:5672/` | Broker URL with the user and password. Empty turns messaging off |
| `RABBITMQ_PUBLISH_TIMEOUT_S` | `5` | Wait for the broker to confirm a message |
| `RABBITMQ_PREFETCH_COUNT` | `10` | Unacknowledged results per replica |
| `AUTH_BASE_URL`, `FILES_BASE_URL`, `GUIDELINES_BASE_URL` | `http://<service>:8080` | Internal services |
| `JWT_PUBLIC_KEY` or `JWT_PUBLIC_KEY_PATH` | none | Auth service public key (PEM content or file) |
| `HTTP_CONNECT_TIMEOUT_S`, `HTTP_READ_TIMEOUT_S` | `2`, `5` | Calls to the internal services |
| `UPLOAD_READ_TIMEOUT_S` | `20` | Sending a brief to the File Service |
| `MAX_BRIEF_SIZE_BYTES` | `20971520` | 20 MB (BR2) |
| `MAX_UPLOADS_PER_HOUR` | `60` | Brief uploads per company (BR6) |
| `MAX_RUNNING_JOBS_PER_COMPANY` | `5` | Jobs running at the same time per company (BR6) |
| `MAX_QUEUED_JOBS_PER_COMPANY` | `100` | Waiting jobs per company before answering 429 |
| `DISPATCH_INTERVAL_S` | `1` | How often queued jobs start and pending tasks are published |
| `IDEMPOTENCY_KEY_TTL_HOURS` | `24` | How long an `Idempotency-Key` is remembered |
| `MAINTENANCE_INTERVAL_S` | `3600` | Cleanup of expired keys, upload events and processed messages |
| `WATCHDOG_INTERVAL_S` | `60` | How often tasks and analyses with no answer are checked |
| `TEXT_TASK_TIMEOUT_S` | `960` | Per attempt once a worker started it, for text and packaging |
| `IMAGE_TASK_TIMEOUT_S` | `600` | Per attempt once a worker started it, for images |
| `QUEUE_TIMEOUT_S` | `10800` | Longest wait in a queue before a task counts as lost; also the limit of a brief analysis |

Demo timings: `WATCHDOG_INTERVAL_S=5` and `TEXT_TASK_TIMEOUT_S=40`, only with `message-broker/definitions.demo.json`.

## Tests and checks

| Command | Windows equivalent | What it does |
|---|---|---|
| `make check` | `.\scripts\check.ps1` | All checks required before a commit: `fmt-check`, `lint`, `test`, `secrets` |
| `make test` | `python -m pytest` | Unit and API tests (no broker or other service needed: they are faked) |
| `make lint` | `python -m ruff check .` | Ruff lint rules (config in `pyproject.toml`) |
| `make fmt` | `python -m ruff format .` | Format the code |
| `make openapi` | `python scripts/export_openapi.py` | Export the contract to `docs/openapi.yaml` |
| `make secrets` | `gitleaks dir --config .gitleaks.toml --redact --no-banner .` | Secret scan of this folder |
| `make vuln` | `python -m pip_audit -r requirements.txt` | Check dependencies for known vulnerabilities |

CI runs the same checks on every push that touches this folder (`.github/workflows/campaign-manager.yml`).

## Docker

```sh
docker build -t brightfield/campaign-manager:dev .
```

The image runs as a normal user, listens on port 8080 and keeps the database on the `/data` volume. Its healthcheck probes `/health/live`.

[`deploy/compose.campaign-manager.yml`](deploy/compose.campaign-manager.yml) is the service for the team's compose file: two replicas sharing the `campaign_db` volume, and Traefik routing only `/api/v1/campaigns`. Its header lists what the main compose file must provide, including `CampaignManager/.env.campaign-manager` (never committed).

## Project layout

```
app/
  main.py         application factory and lifespan (database, broker, background loops)
  config.py       settings loaded from environment variables
  api/            HTTP routes and the OpenAPI error responses
  services/       business rules: campaigns, briefs, analysis, jobs, dispatch, results, retry
  domain/         enums, brief validation and the per-channel asset plan
  messaging/      RabbitMQ connection, message schemas, publisher and results consumer
  clients/        Auth, File Service and Best Practices clients
  background/     dispatcher, watchdog and periodic cleanup
  core/           errors, security (JWT), logging, correlation id, metrics
  db/             SQLAlchemy models and engine
docs/openapi.yaml API contract (generated)
deploy/           compose service for the team's compose file
scripts/          check.ps1 and export_openapi.py
tests/            tests, with fakes of the broker and the other services in tests/utils
```

## Conventions

- Code, comments, docs and commit messages are in English. Commits use Conventional Commits with the scope `campaign-manager`.
- Never commit secrets. `.env` files are git-ignored, and `.env.example` documents the variables.
