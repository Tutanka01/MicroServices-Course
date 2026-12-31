# Best Practices Service

The Best Practices Service owns the **publishing guidelines** of each channel
(LinkedIn, Instagram, TikTok, Web): the `IGuidelines` interface of the Software Architecture
Document. It:

- gives the active guidelines of a channel, or a **pinned version** (`v2`...), so a running
  generation job keeps the version it started with (BR5);
- lets the platform administrator publish the next version, which becomes the active one.
  Old versions are never changed or deleted;
- runs a **poller** that reads the public documentation of each channel and records content
  changes for the administrator. The poller never publishes a guideline by itself.

Python 3.12, FastAPI, SQLite (`knowledge_db`, WAL mode, busy timeout 5 s). No RabbitMQ.

## Endpoints

Contract: [`docs/openapi.json`](docs/openapi.json). After a change of a route or a model, write it again with
`python -m scripts.export_openapi` (a test fails until you do).

| Route | Who calls it | What it does |
|---|---|---|
| `GET /api/v1/guidelines/{channel}?version=vN` | browser (marketing_user, platform_admin) | active guidelines, or the pinned version |
| `GET /api/v1/guidelines/{channel}/versions` | browser (marketing_user, platform_admin) | version history, newest first |
| `PUT /api/v1/admin/guidelines/{channel}` | browser (platform_admin) | publish the next version and make it active |
| `GET /api/v1/admin/guidelines/changes?status=PENDING\|REVIEWED` | browser (platform_admin) | changes found by the poller, newest first |
| `GET /internal/v1/guidelines` | campaign-manager | `[{channel, version}]`: the active version of every channel, to pin at job start |
| `GET /internal/v1/guidelines/{channel}?version=vN` | generation-worker | same answer as the public route, without a user JWT |
| `GET /health/live`, `/health/ready`, `/metrics` | Docker, Prometheus | probes and metrics |

`{channel}` is `LINKEDIN`, `INSTAGRAM`, `TIKTOK` or `WEB`. Errors use the format of the
architecture document: `{"error": {"code", "message"}, "correlationId"}`.

The `/api/v1/*` routes need a JWT signed by Auth & Company (RS256, see
`auth-service/JWT_CONTRACT.md`). `/internal/*` and `/metrics` have no authentication in the
MVP (team decision): they trust the backend network, and answer `404` to any request that came
through the gateway (`X-Forwarded-For` or `X-Forwarded-Host` present).

### Guideline shape

```json
{
  "channel": "LINKEDIN",
  "version": "v1",
  "rules": ["Use a professional tone.", "End with a call to action."],
  "formatSpecifications": {
    "POST": {"maxChars": 3000, "maxHashtags": 3},
    "ARTICLE": {"minWords": 600, "maxWords": 2000}
  },
  "changeNote": "Initial guidelines",
  "publishedAt": "2026-12-03T10:15:00+00:00",
  "active": true
}
```

- `rules`: free text for the LLM.
- `formatSpecifications`: limits the generation-worker checks, keyed by asset kind. Limits:
  `maxChars`, `minWords`, `maxWords`, `minHashtags`, `maxHashtags` (missing = no limit).
- Asset kinds of each channel: LinkedIn `POST`, `ARTICLE`; Instagram `CAPTION`, `HASHTAGS`;
  TikTok `VIDEO_SCRIPT`, `CAPTION`; Web `BLOG_ARTICLE`, `META_DESCRIPTION`.

The body of the admin `PUT` is `{rules, formatSpecifications, changeNote}`. The publisher is
taken from the token. Publishing a version marks the `PENDING` changes of that channel as
`REVIEWED`.

## Configuration

All settings are environment variables (see `.env.example`):

| Variable | Default (local) | Meaning |
|---|---|---|
| `DATABASE_PATH` | `data/knowledge_db.sqlite3` | SQLite file (`/data/...` in Docker, on a volume) |
| `JWT_PUBLIC_KEY_PATH` | `keys/jwt_public.pem` | public key of Auth & Company |
| `SOURCES_PATH` | `config/sources.local.json` | list of public sources for each channel |
| `POLL_INTERVAL_SECONDS` | `1440` | time between two poller rounds (1 real day / 60) |
| `POLLER_ENABLED` | `true` | `false` = do not start the poller |
| `LOG_LEVEL` | `INFO` | `DEBUG` also shows the health check requests |

Never commit `.env`, keys (`*.pem`) or the `data/` folder.

## Run it on Windows

```powershell
cd best-practices
py -3.12 -m venv .venv
.\.venv\Scripts\Activate.ps1
pip install -r requirements-dev.txt
$env:JWT_PUBLIC_KEY_PATH = "..\auth-service\keys\jwt_public.pem"
uvicorn app.main:app --port 8081
```

Open http://localhost:8081/docs, click **Authorize** and paste a token from Auth & Company.

Tests:

```powershell
python -m pytest -q
```

## The poller

`config/sources.json` (Docker) and `config/sources.local.json` (local) list the sources:
`{"LINKEDIN": ["http://..."], ...}`. Only `http://` and `https://` addresses are used.

For each source the poller downloads the page, keeps only the visible text (no tags, scripts
or styles) and compares its SHA-256 with the last visit:

- first visit: starting point only, not a change;
- different text: a new `PENDING` change;
- error (timeout, HTTP error, page over 2 MB): logged and counted, the last good hash is kept.

One broken source never stops the others, and the poller never stops the service.

### Simulated sources for the demo

`mock_sources/*.html` are fake documentation pages. Editing one simulates a rule change.

```powershell
# terminal 1
python -m http.server 8000 --directory mock_sources
# terminal 2
$env:POLL_INTERVAL_SECONDS = "5"
uvicorn app.main:app --port 8081
```

Change a value in `mock_sources/linkedin.html`, wait one round, then call
`GET /api/v1/admin/guidelines/changes` as platform_admin.

## Docker

```powershell
docker build -t best-practices .
docker run -d --name best-practices -p 8081:8080 `
  -v bp-data:/data `
  -v "${PWD}\..\auth-service\keys\jwt_public.pem:/run/keys/jwt_public.pem:ro" `
  -e JWT_PUBLIC_KEY_PATH=/run/keys/jwt_public.pem `
  best-practices
```

- Port 8080 inside the container, non-root user `appuser`, database on the `/data` volume.
- The HEALTHCHECK calls `/health/ready` (database readable and writable).
- Logs: one JSON line per event on the standard output, with `correlationId`
  (the caller's `X-Correlation-ID` when it is safe, otherwise a new one; `poll-<uuid>` for
  each poller round).
- Metrics (`bp_*`): requests and times by route, versions published, source checks
  (`ok`/`error`) and changes detected by channel.

### For the team's docker-compose

- **One replica only**: a second copy would run the poller twice.
- Traefik routes only `PathPrefix(/api/v1/guidelines)` and `PathPrefix(/api/v1/admin)` to this
  service. Never `/internal` or `/metrics`.
- Mount the Auth public key read-only and set `JWT_PUBLIC_KEY_PATH`.
- Add a `mock-sources` container that serves `best-practices/mock_sources` on port 8000
  (`config/sources.json` points to `http://mock-sources:8000/...`).

## Open points

- The v1 starting values are examples, to be confirmed by the team.
- Media specifications (image and video sizes) are waiting for the media worker.
- The routes `/versions` and `/admin/guidelines/changes` must be added to Table 7 of the
  architecture document.
