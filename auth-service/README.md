# Auth & Company Service

Owns the accounts, the companies and their versioned brand profiles, and signs the access tokens that every
service checks. Python 3.12, FastAPI, SQLite (`auth_db`).

- API contract: [`docs/openapi.json`](docs/openapi.json), also served at `/docs` when the service runs.
- Token contract: [`JWT_CONTRACT.md`](JWT_CONTRACT.md).

## Endpoints

| Route | Who calls it | What it does |
|---|---|---|
| `POST /api/v1/auth/register` | browser | create a company and its first marketing user |
| `POST /api/v1/auth/login` | browser | return an access token, valid 45 minutes |
| `GET`, `PUT /api/v1/company/profile` | browser (marketing_user) | read the brand profile, or save a new version |
| `GET /internal/v1/companies/{companyId}/profile?version=brand_vN` | other services | one version of a profile, the current one by default |
| `GET /internal/v1/auth/public-key` | other services | the public key of the tokens |
| `GET /health/live`, `/health/ready`, `/metrics` | Docker, gateway, Prometheus | probes and metrics |

`/internal/*` and `/metrics` answer 404 to a request that came through the gateway.

## Run it alone

The root `docker-compose.yml` starts it with the rest of the platform. Alone, from this folder:

```sh
python -m venv .venv && . .venv/bin/activate      # Windows: .venv\Scripts\activate
pip install -r requirements-dev.txt
python scripts/generate_keys.py                   # once: keys/, git-ignored
uvicorn app.main:app --port 8082
```

Settings are environment variables, listed with their defaults in [`.env.example`](.env.example).
`python -m scripts.seed_demo` creates 3 demo companies, 15 users and the platform administrator; it asks for
their passwords.

## Checks

```sh
python -m pytest -q
python -m scripts.export_openapi                  # after a change of a route or a model
```

CI runs the tests, builds the image and scans for secrets (`.github/workflows/auth-service.yml`).
