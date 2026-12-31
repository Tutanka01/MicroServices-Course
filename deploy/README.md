# Running the whole platform

`docker-compose.yml` at the repository root starts every service on one machine, behind one
gateway. It holds the shared infrastructure and the services without a compose snippet; the
file-service, generation-worker and campaign-manager keep their own snippet in their
`deploy/` folder, and the root `.env` adds them through `COMPOSE_FILE`.

Once it runs: [operations guide](OPERATIONS.md), [update and rollback guide](UPDATE_ROLLBACK.md).

## First run

**You need** Docker with Compose v2, `git`, `openssl` and `jq` (`curl`, `unzip` and `python3` too for
the check of step 4), about 8 GB of memory for Docker, internet for the first build, and the free
ports 443, 8080 and 15672 (3001 for Grafana). To change a port, edit `.env`
after step 2 and run step 2 again.

```sh
# 1. Get the submitted version (its tag is on the first page of the architecture document)
git clone https://github.com/Tutanka01/MicroServices-Course.git
cd MicroServices-Course
git checkout v1.0-final

# 2. Configure: .env, broker passwords, JWT and TLS keys, env files (keeps existing ones)
sh scripts/dev-setup.sh

# 3. Build and start
docker compose up -d --build
docker compose ps              # every service healthy after ~30 s

# 4. Check: one full campaign, from registration to the ZIP
sh scripts/e2e.sh

# 5. Create the test accounts (it asks you to choose two passwords)
docker compose exec auth-company python -m scripts.seed_demo
```

On Windows, run `scripts\dev-setup.cmd` in step 2: same files, PowerShell only
(no `openssl`, no `jq`). See "Windows" in the [root README](../README.md#windows).

Then open <https://localhost> (frontend and public API) and accept the self-signed certificate.
RabbitMQ management: <http://localhost:15672>.

### Test accounts

| Account | Role |
|---|---|
| `alex@northwind.test` | marketing user of Northwind Coffee |
| `alex@bluepeak.test` | marketing user of Bluepeak Outdoor |
| `alex@lumen.test` | marketing user of Lumen Studio |
| `admin@brightfield.test` | platform administrator: channel guidelines only, no company data |

Each company also has `blair`, `casey`, `drew` and `emery`. The two passwords, one for the users and
one for the administrator, must differ and have at least 12 characters. They are not in the
repository. Running step 5 again changes nothing, not even the passwords.

### Demonstration

1. Log in as `alex@northwind.test`, create a campaign and upload a brief (PDF, DOCX, PPTX, TXT or MD).
2. Start the generation, watch the assets arrive, then download the ZIP.
3. Copy the address of the campaign, log in as `alex@bluepeak.test` and open it: not found.

## HTTPS

The gateway is the image of `api-gateway/`: HTTPS only, timeouts, rate limits, access log,
metrics and `X-Correlation-ID` (see [api-gateway/README.md](../api-gateway/README.md)).

- It serves `https://localhost` on port 443 (`BRIGHTFIELD_HTTPS_PORT`). Port 8080
  (`BRIGHTFIELD_HTTP_PORT`) only redirects to `https://localhost/`.
- If port 443 is taken on your machine, set `BRIGHTFIELD_HTTPS_PORT=8443` in `.env`, run the
  setup script again (it writes `VITE_API_BASE_URL=https://localhost:8443` in
  `WebFrontEnd/.env`), rebuild, then open <https://localhost:8443> directly: the redirect from
  port 8080 still points to port 443.
- The certificate is self-signed for `localhost` and `127.0.0.1`, valid 30 days, in
  `api-gateway/certs/` (git-ignored). The setup script writes it, and writes a new one when it
  expires within a day. The browser warns about it once; `curl` needs
  `--cacert api-gateway/certs/tls.crt`.
- **Checkouts set up before HTTPS:** `WebFrontEnd/.env` still says `http://localhost:8080`, and
  the browser blocks those calls (mixed content). Run the setup script again: it replaces a
  `VITE_API_BASE_URL` that is neither empty nor the gateway's HTTPS URL, and adds the settings
  missing from an older `.env`. Then `docker compose up -d --build`.
- Metrics (`:8082/metrics`) stay on the `backend` network, for Prometheus only.

Check the whole flow with `sh scripts/e2e.sh`: it registers a new account, uploads a
brief in each format (and a scanned PDF, which must be refused), and runs one campaign with
images up to the ZIP download, through the gateway only. CI runs it on every push and pull
request to `main` (`.github/workflows/e2e.yml`).

Stop with `docker compose down` (keeps the data), or `docker compose down -v` to delete the
volumes (databases, MinIO, broker state).

## What runs

| Service | Replicas | Public routes (through the gateway) | Owner of its config |
|---|---|---|---|
| gateway (Traefik v3.6) | 1 | ports 443 and 8080 (redirect) on 127.0.0.1 | `api-gateway/` |
| rabbitmq | 1 | management UI on 127.0.0.1:15672 | `message-broker/` |
| auth-company | 1 | `/api/v1/auth`, `/api/v1/company` | this file |
| best-practices | 1 | `/api/v1/guidelines`, `/api/v1/admin/guidelines` | this file |
| campaign-manager | 2 | `/api/v1/campaigns` | `CampaignManager/deploy/` |
| file-service, minio, minio-init | 2, 1, once | `/api/v1/files` | `file-service/deploy/` |
| generation-worker | 1 (`--scale generation-worker=3`) | none | `campaign-generation-worker/deploy/` |
| analysis-worker | 1 | none | this file |
| llm-api (stand-in) | 1 | none | `deploy/llm-api/` |
| mock-sources | 1 | none | `best-practices/mock_sources/` |
| media-worker | 1 | none | this file |
| web-frontend | 1 | everything else (`/`) | this file |
| autoheal | 1 | none | this file |
| prometheus, grafana | off (`--profile monitoring`) | Grafana on 127.0.0.1:3001 | `deploy/monitoring/` |

`/internal/*`, `/health/*` and `/metrics` are never routed: they are reachable on the
`backend` network only. MinIO is on the `data` network, which has no access to the outside.

## Monitoring

```sh
docker compose --profile monitoring up -d
```

Then open <http://localhost:3001> (`BRIGHTFIELD_GRAFANA_PORT` in `.env`): one dashboard with the
health of the services, traffic and latency at the gateway, jobs, tasks and queues. It is
read-only and needs no login, and is reachable from this machine only. Prometheus itself is not
published. The analysis and media workers expose no metrics: follow them through their queues.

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
