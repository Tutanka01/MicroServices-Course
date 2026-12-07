# Running the whole platform

`docker-compose.yml` at the repository root starts every service on one machine, behind one
gateway. It holds the shared infrastructure and the services without a compose snippet; the
file-service, generation-worker and campaign-manager keep their own snippet in their
`deploy/` folder, and the root `.env` adds them through `COMPOSE_FILE`.

## First run

```sh
sh scripts/dev-setup.sh        # .env, broker passwords, JWT keys, env files (never overwrites)
docker compose up -d --build
docker compose ps              # every service healthy after ~30 s
```

On Windows, run `scripts\dev-setup.cmd` instead of the first line: same files, PowerShell only
(no `openssl`, no `jq`). See "Windows" in the [root README](../README.md#windows).

Then open <http://localhost:8080> (frontend and public API). RabbitMQ management:
<http://localhost:15672>.

Check the whole flow with `sh scripts/e2e.sh`: it registers a new account and runs one campaign,
from the brief to the ZIP download, through the gateway only. CI runs it on every push and pull
request to `main` (`.github/workflows/e2e.yml`).

Stop with `docker compose down` (keeps the data), or `docker compose down -v` to delete the
volumes (databases, MinIO, broker state).

## What runs

| Service | Replicas | Public routes (through the gateway) | Owner of its config |
|---|---|---|---|
| gateway (Traefik v3.6) | 1 | port 8080 on 127.0.0.1 | this file |
| rabbitmq | 1 | management UI on 127.0.0.1:15672 | `message-broker/` |
| auth-company | 1 | `/api/v1/auth`, `/api/v1/company` | this file |
| best-practices | 1 | `/api/v1/guidelines`, `/api/v1/admin/guidelines` | this file |
| campaign-manager | 2 | `/api/v1/campaigns` | `CampaignManager/deploy/` |
| file-service, minio, minio-init | 2, 1, once | `/api/v1/files` | `file-service/deploy/` |
| generation-worker | 1 (`--scale generation-worker=3`) | none | `campaign-generation-worker/deploy/` |
| analysis-worker | 1 | none | this file |
| llm-api (stand-in) | 1 | none | `deploy/llm-api/` |
| mock-sources | 1 | none | `best-practices/mock_sources/` |
| media-worker | off (`--profile media`) | none | this file |
| web-frontend | 1 | everything else (`/`) | this file |
| autoheal | 1 | none | this file |

`/internal/*`, `/health/*` and `/metrics` are never routed: they are reachable on the
`backend` network only. MinIO is on the `data` network, which has no access to the outside.

## Broker passwords

`message-broker/definitions*.json` hold only password hashes, so nobody can log in with them.
`scripts/dev-setup.sh` gives each broker user a random password (`BROKER_PASSWORD_<USER>` in
`.env`) and writes `deploy/rabbitmq/definitions.local.json`: the same topology, users and
permissions, with the hashes of these passwords. `docker-compose.yml` passes them to the
services, so their env files need no broker password. Run the script again after a change in
`message-broker/`, then `docker compose up -d --force-recreate rabbitmq`.

## Demo timings

Set `BRIGHTFIELD_BROKER_DEFINITIONS=definitions.demo.json` in `.env`, `GW_TIME_SCALE=60` in
`campaign-generation-worker/.env.generation-worker`, and `WATCHDOG_INTERVAL_S=5`,
`TEXT_TASK_TIMEOUT_S=40` in `CampaignManager/.env.campaign-manager`, run
`sh scripts/dev-setup.sh` (it rebuilds the local definitions), then `docker compose up -d` again. Delete the broker state first (`docker compose down -v`), since
RabbitMQ keeps the queues it already declared.

## llm-api

The analysis worker calls an LLM over HTTP (`POST /api/v1/analyze`). No such service exists in
the repository, so `deploy/llm-api/server.py` stands in for it: a few lines of standard-library
Python that build a deterministic analysis from the brief text. Replace it if the analysis team
ships a simulator.
