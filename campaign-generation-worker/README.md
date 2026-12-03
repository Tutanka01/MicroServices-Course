# Campaign Generation Worker

Part of the **Brightfield** platform (see the Software Architecture Document).

The generation worker has two jobs, and no public API:

1. **Text generation (FR8)**: it consumes `campaign.generation`. Each message asks for one text asset, for example a LinkedIn post. The worker:
   - builds the prompt from the brief analysis, the brand profile and the channel guideline,
   - calls the LLM,
   - stores the asset through the File Service,
   - reports the outcome on `campaign.results` (a fanout exchange bound to the queue of the same name).
2. **Packaging (FR11)**: it consumes `campaign.package`. It assembles the campaign ZIP and its `manifest.json`, then stores them and reports the outcome.

> Status: text generation works end to end with the simulated LLM provider (`GW_LLM_PROVIDER=simulated`): profile and
> guideline from auth-company and best-practices, prompt, generation with one repair, Markdown stored in file-service,
> `task.succeeded` on `campaign.results`, through the processing protocol (task log, confirmed results, retries,
> dead-lettering, circuit breaker with deferrals, RabbitMQ reconnection, bounded graceful shutdown). Packaging works
> end to end too: the delivered files are downloaded from file-service into a ZIP with its `manifest.json`, stored as
> a `package` (see "Packaging" below). The OpenAI provider (`GW_LLM_PROVIDER=openai`) is written and tested against a
> fake OpenAI server only: it has not been run against the real API yet (see "OpenAI" below).

## Requirements

- Go 1.27+
- [golangci-lint](https://golangci-lint.run) v2
- [gitleaks](https://github.com/gitleaks/gitleaks) v8

On macOS: `brew install go golangci-lint gitleaks`.

## Usage

```sh
make build                      # builds bin/generation-worker
./bin/generation-worker version
./bin/generation-worker help
./bin/generation-worker healthcheck   # GET /health/live on GW_HTTP_ADDR; exit 0 on 200, else 1
```

Local run against the dev broker (`deploy/rabbitmq/README.md` explains how to get the definitions) and the dev
stubs of best-practices, auth-company and file-service (`make stubs`, see below):

```sh
make dev-up                                     # RabbitMQ with the shared definitions (demo delays)
make stubs &                                    # dev stubs on 127.0.0.1:8090
GW_AMQP_HOST=localhost GW_AMQP_USER=generation-worker GW_AMQP_PASSWORD=<dev password> \
GW_DB_PATH=./data/generation.db GW_TIME_SCALE=60 \
GW_BEST_PRACTICES_URL=http://localhost:8090 GW_AUTH_COMPANY_URL=http://localhost:8090 GW_FILE_SERVICE_URL=http://localhost:8090 \
  ./bin/generation-worker run
GW_PUBLISH_AMQP_URL=amqp://generation-worker:<dev password>@localhost:5672/ \
  go run ./cmd/publish-task -file contracts/examples/campaign.generation.requested.json -via-retry
GW_TEST_AMQP_URL=amqp://generation-worker:<dev password>@localhost:5672/ make test-integration
```

Integration tests (`-tags integration`) need the dev broker with the **demo** definitions (retry delays of 167 ms,
1 s and 5 s). `GW_TEST_AMQP_URL` names a user with the permissions of `generation-worker`. That user can neither read
`campaign.results` nor `campaign.dead-letter`, so the tests count their messages. To also check the messages
themselves, set `GW_TEST_OBSERVER_AMQP_URL` to a user that may read those two queues (configure and write `^$`):
the tests then **consume** the messages of these queues (dev broker only).

## Configuration

The worker reads environment variables only. Every variable starts with `GW_`, except `OPENAI_API_KEY`. `.env.example` lists all of them with their defaults. An invalid configuration stops the worker at startup, and the error lists every problem it found.

| Variable | Default | Description |
|---|---|---|
| `GW_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `GW_TIME_SCALE` | `1` | Divides the provider-related durations (`60` in the demo) |
| `GW_CONCURRENCY` | `1` | Prefetch per consumer (1–64) |
| `GW_HTTP_ADDR` | `:8080` | Health and metrics server (`/health/live`, `/health/ready`, `/metrics`); also read by `healthcheck` |
| `GW_SHUTDOWN_GRACE` | `30s` | Time the tasks in progress get to finish after SIGTERM; then they are requeued (keep `stop_grace_period` above it + 3 s) |
| `GW_DB_PATH` | `/data/generation.db` | SQLite task log, shared by the replicas |
| `GW_AMQP_HOST` / `GW_AMQP_PORT` | `rabbitmq` / `5672` | RabbitMQ address |
| `GW_AMQP_USER` / `GW_AMQP_PASSWORD` | required | RabbitMQ credentials |
| `GW_AMQP_VHOST` | `/` | RabbitMQ virtual host |
| `GW_AMQP_HEARTBEAT` | `30s` | AMQP heartbeat |
| `GW_AMQP_CONFIRM_TIMEOUT` | `5s` | Wait for the broker to confirm a published message |
| `GW_BEST_PRACTICES_URL` | required | Base URL of best-practices |
| `GW_AUTH_COMPANY_URL` | required | Base URL of auth-company |
| `GW_FILE_SERVICE_URL` | required | Base URL of file-service |
| `GW_HTTP_CONNECT_TIMEOUT` | `2s` | Internal HTTP calls: connection |
| `GW_HTTP_RESPONSE_HEADER_TIMEOUT` | `5s` | Internal HTTP calls: wait for the response headers; also bounds a JSON call and the upload of a text asset end to end |
| `GW_HTTP_TRANSFER_TIMEOUT` | `20s` | Upload of a package, download of one file |
| `GW_LLM_PROVIDER` | `simulated` | `simulated` or `openai` |
| `GW_LLM_TIMEOUT` | `180s` | One LLM call (scaled) |
| `GW_LLM_TIMEOUT_MIN` | `6s` | Floor of the scaled LLM timeout (≥ 2 × the simulator's 3 s max latency) |
| `GW_BREAKER_OPEN_DURATION` | `30s` | How long the circuit breaker stays open (scaled) |
| `GW_SIM_CONTROL_FILE` | `/data/sim-control.json` | Runtime control of the simulator |
| `OPENAI_API_KEY` | required with `openai` | OpenAI API key |
| `GW_OPENAI_MODEL` | required with `openai` | OpenAI model name |
| `GW_OPENAI_TEMPERATURE` | (unset) | Optional, `0` to `2`; unset leaves the model default (some reasoning models refuse it) |
| `GW_TEXT_TASK_DEADLINE` | `10m` | One text attempt, end to end (scaled) |
| `GW_TEXT_TASK_DEADLINE_MIN` | `30s` | Floor of the scaled text deadline |
| `GW_PACKAGE_TASK_DEADLINE` | `120s` | One packaging attempt (not scaled) |

The scaled values are logged at startup under `config.effective`. At startup, the worker also checks that the text deadline is longer than 2 LLM calls (generation and repair) plus 3 internal HTTP calls (guideline, brand profile, upload of the text asset), each bounded by `GW_HTTP_RESPONSE_HEADER_TIMEOUT`.

Logs are JSON on stdout. Every line has `timestamp` (UTC), `level`, `message`, `service`, `replica` and `version`. Secrets are never logged: the AMQP URL is masked, and the OpenAI key only shows up as `openaiKeySet`.

## Health and metrics

The worker serves on `GW_HTTP_ADDR` (default `:8080`). This port is internal: never publish it and never route it
through Traefik.

| Path | Answer |
|---|---|
| `GET /health/live` | `200 {"status":"ok"}` while the process serves HTTP. The Docker `HEALTHCHECK` uses it, so a RabbitMQ outage does not restart the container. |
| `GET /health/ready` | `200` when the SQLite task log is writable, the RabbitMQ connection is open, the topology was found and both task queues are consumed; otherwise `503 {"status":"unavailable","failed":["amqp","topology","consumers"]}`. The body names the failing checks (`sqlite`, `amqp`, `topology`, `consumers`) and gives no other detail. |
| `GET /metrics` | Prometheus metrics (own registry, `gw_` prefix) |

The server starts before the worker connects to RabbitMQ and stops after the consumers have drained. When the
broker cannot be reached, the worker retries the connection with a backoff from 1 s to 30 s. During that time,
`/health/ready` answers 503 and `gw_amqp_connected` is 0.

If the connection, a channel or a consumer is lost later (broker restart, network cut, consumer cancelled), the worker
does not exit: it closes the connection, answers 503 on `/health/ready`, and connects again with the same backoff
(counted in `gw_amqp_reconnects_total`, logged with `"event":"amqp_reconnected"`). Tasks in progress go on: their
results are published once the worker is connected again (within the 30 s publish budget), but their deliveries can
no longer be acknowledged on the lost channel, so RabbitMQ redelivers them and the task log replays the recorded
outcome without running the task again.

Manual check (dev broker, worker running on the host as above): `docker restart generation-worker-dev-rabbitmq-1`,
then `/health/ready` answers 503 until the broker is back, then 200; `gw_amqp_reconnects_total` is 1, and a task
published after the restart is processed.

| Metric | Type | Labels |
|---|---|---|
| `gw_build_info` | gauge (always 1) | `version`, `go_version` |
| `gw_amqp_connected` | gauge (1 when the connection is open) | none |
| `gw_amqp_reconnects_total` | counter: successful connections after a lost one | none |
| `gw_tasks_total` | counter: settled deliveries | `task_type`, `status` (protocol outcome: `succeeded`, `failed`, `retried`, `deferred`, `replayed`, `stale`, `requeued`, `dead_lettered`), `error_code` (empty when there is no error) |
| `gw_task_duration_seconds` | histogram: handler duration of one attempt (buckets 0.25 s to 300 s) | `task_type` |
| `gw_task_queue_wait_seconds` | histogram: time in the queue before the first attempt, from the AMQP `timestamp` (buckets 0.1 s to 1800 s); retries, deferrals and redeliveries are left out | `task_type` |
| `gw_tasks_in_flight` | gauge: handlers running now | `task_type` |
| `gw_task_attempts` | histogram: attempt that ended each run, success or final failure (buckets 1 to 5) | `task_type` |
| `gw_publish_failures_total` | counter: publishes not confirmed by the broker, each try counted | `kind` (`started`, `result`, `retry`) |
| `gw_circuit_breaker_state` | gauge: LLM circuit breaker, `0` closed, `1` open, `2` half-open | none |
| `gw_circuit_breaker_transitions_total` | counter: breaker state changes | `to` (`closed`, `open`, `half-open`) |
| `gw_http_client_requests_total` | counter: calls to internal services | `dependency` (`best-practices`, `auth-company`, `file-service`), `code_class` (`2xx`, `4xx`, `5xx`, `error` when no answer) |
| `gw_http_client_duration_seconds` | histogram: time until the response headers (buckets 5 ms to 20 s) | `dependency` |
| `gw_package_size_bytes` | histogram: size of the packages stored (buckets 4 KiB to 256 MiB, ×4) | none |

`task_type` is `TEXT_GENERATION`, `PACKAGING` or `unknown` (an undecodable message). No label ever holds a company or
task ID. Each metric is added in the step that creates the behaviour it measures.

## OpenAI

With `GW_LLM_PROVIDER=openai` the worker calls the Chat Completions API of `https://api.openai.com/v1` (fixed:
`OPENAI_BASE_URL` is ignored) with the official Go SDK (`openai-go/v3`):

- Structured Outputs with a strict JSON Schema (`title`, `body`, `hashtags`, `callToAction`, `sections`, `scenes`);
- `store=false`, `n=1`, `max_completion_tokens` per asset kind, no tools;
- no SDK retries (the processing protocol retries, behind the circuit breaker); each request is bounded by the scaled
  LLM timeout; redirects are not followed; answers are capped at 1 MiB.

| OpenAI answer | Error code |
|---|---|
| `refusal` set, or `finish_reason=content_filter` | `AI_CONTENT_REFUSED` |
| `finish_reason=length`, or content that is not the JSON object | one repair call, then `OUTPUT_CONSTRAINT_VIOLATION` |
| `429` | `AI_PROVIDER_RATE_LIMITED` (the next retry waits at least `Retry-After`) |
| `429` with `insufficient_quota`, `400`, `401`, `403`, `404`, `422` | `AI_PROVIDER_REJECTED` (not retried) |
| `408`, `409`, `5xx`, connection error | `AI_PROVIDER_UNAVAILABLE` |
| timeout | `AI_PROVIDER_TIMEOUT` |

The provider's error message is never kept (it may quote the key). Each text asset of a `task.succeeded` carries a
`generation` object: provider, model that answered, prompt template version, tokens and LLM calls (never a prompt or
text). Use a project key with a spend limit. The SDK also reads `OPENAI_ORG_ID` and `OPENAI_PROJECT_ID` if they are set.

## Packaging

A `campaign.package` task lists every asset of the job. The worker builds `package_<campaignId>_<jobId>.zip`:

- one entry per delivered asset, named from the channel, the asset kind and the content type only
  (`linkedin/post.md`, `linkedin/image.png`, `tiktok/video.mp4`; a second asset with the same name gets `_2`);
  text is deflated, media are stored as they are;
- `manifest.json` (last entry): campaign, job, `generatedAt`, `brandProfileVersion`, `status`
  (`SUCCEEDED`, `PARTIALLY_SUCCEEDED`, `FAILED`; informative only), `delivered[]` (path, channel, kind, task,
  guideline version, content type, size) and `missing[]` (with the error reported for the asset, message cut at 500
  characters). When every asset failed, the ZIP holds the manifest only.

Each file is downloaded with `companyId` and must carry the task's campaign and its own asset task in
`X-Campaign-Id` / `X-Task-Id`. A delivered file that is gone (`404`), carries other labels, is announced over 100 MiB
or is served with another content type than declared is left out and listed in `missing[]`; the package still
succeeds. Any other failure (file-service down, bytes not matching `X-Content-SHA256`) fails the attempt, which is
retried with a new ZIP. The ZIP is written to a temporary file in `/tmp` (the container's tmpfs, 256 MiB; package
limit 200 MiB), deleted when the attempt ends; files older than one hour left by a crash are removed at startup.

## Experiments

`scripts/` drives the dev stack of this folder (`make dev-workers`, demo timings) for the experiments of the SAD.
They need `docker`, `jq`, `curl`, `go`, and `GW_PUBLISH_AMQP_URL` (a RabbitMQ user allowed to publish to
`campaign.retry`, e.g. the worker's own); they print a `PASS`/`FAIL` line per criterion and exit 1 on a failure.

| Script | What it does | Checks |
|---|---|---|
| `scripts/e3_kill.sh` | Slow simulator, publishes `E3_TASKS` (6) tasks, `SIGKILL`s the replica that starts the first one, starts it again (Docker does not restart a container killed through its API) | killed replica consuming again < 30 s after the kill; its task redelivered and final; every task final at attempt ≤ 4; no task with two files in the stub file-service |
| `scripts/e4_outage.sh` | Simulator answers 5xx, publishes `E4_TASKS` (10) tasks, then puts the provider back and publishes `E4_AFTER_TASKS` (5) more | breaker opens; every outage task final within 30 s (R4 / 60); dead-letter queue grows by the number of failed tasks; tasks after the recovery succeed |

The simulator is driven by the control files of `scripts/sim-control/` (copied into the shared `/data` volume with
`docker cp`); `normal.json` (the defaults) is put back at the end. `GW_CONCURRENCY` sets the prefetch of each
consumer, and the dashboards read `gw_tasks_total` per replica (Prometheus scrapes each one).

## Stopping

On SIGTERM (or SIGINT) the worker stops taking deliveries (the prefetched ones go back to the queue) and answers 503
on `/health/ready`. The tasks in progress get `GW_SHUTDOWN_GRACE` to finish normally: their result is published and
their delivery acknowledged. A task still running after it is abandoned: its context is cancelled and its delivery is
nacked with requeue, so another replica runs it again. It is never reported as `task.failed`, and if its outcome was
already recorded the task log replays it once. A task that ignores the cancellation for 3 s more is left behind: the
connection is closed (RabbitMQ requeues the delivery) and the process exits. A second signal ends the process at once.

## Container

```sh
make docker-build                  # image generation-worker:dev (IMAGE=... to rename)
```

The `Dockerfile` uses two stages. The first builds a static binary (`CGO_ENABLED=0 -trimpath -s -w`; version and
commit are injected with `-ldflags -X`). The second copies it into `gcr.io/distroless/static:nonroot`, so the image
has no shell and no curl.

- The image runs as user `65532`.
- `/data` is owned by `65532` and holds the SQLite task log. Mount a named volume there, shared by all replicas.
- `HEALTHCHECK` runs `generation-worker healthcheck` every 5 s (timeout 2 s, 3 retries, start period 5 s).
- Nothing secret is baked into the image. `.dockerignore` only sends `go.mod`, `go.sum`, `cmd/` and `internal/`, without the tests.

**Compose service for the team:** `deploy/compose.generation-worker.yml`. It covers:

- the environment from `campaign-generation-worker/.env.generation-worker` (git-ignored there; do not put it at the repository root);
- the `/data` volume, with `read_only`, a `/tmp` tmpfs, `cap_drop: ALL` and `no-new-privileges`;
- `stop_grace_period: 35s`, above `GW_SHUTDOWN_GRACE` (30 s) + 3 s (see "Stopping" below);
- `expose: 8080` and no `ports:`;
- the networks `backend` and `data`.

Prometheus must scrape **each replica**, for example with `dns_sd_configs` on the service name (example in the file).
The compose build reads `GW_VERSION` and `GW_COMMIT` (version labels); `GW_IMAGE` names the image.

**Three replicas next to the dev broker and the dev stubs** (profile `worker`, so `make dev-up` still starts RabbitMQ
only). The replicas call the `devstubs` container (image target `devstubs` of the `Dockerfile`) for best-practices,
auth-company and file-service; its port is published on `127.0.0.1:8090` to inspect the stored files.

```sh
export GW_AMQP_PASSWORD=<dev password of generation-worker>   # or put it in .env (git-ignored)
make dev-workers                   # builds the images, starts RabbitMQ + dev stubs + 3 replicas, waits until they are healthy
docker compose -f docker-compose.dev.yml ps
docker compose -f docker-compose.dev.yml logs -f generation-worker
make dev-down
```

End-to-end check of a text task (LINKEDIN/POST): publish the example task, then look at the file stored in the stub and
at the results (`task.started`, then `task.succeeded` with the `fileId`) in the management UI (`http://localhost:15672`,
queue `campaign.results`, with a user allowed to read it).

```sh
GW_PUBLISH_AMQP_URL=amqp://generation-worker:<dev password>@localhost:5672/ \
  go run ./cmd/publish-task -file contracts/examples/campaign.generation.requested.json -via-retry -task-id task_e2e_1
curl -s localhost:8090/dev/files | jq
curl -s 'localhost:8090/internal/v1/files/<fileId>/content?companyId=company_001'
```

`GW_AMQP_USER` (default `generation-worker`) can name another dev user with the same permissions.

To read a probe without publishing a port, run a throwaway container in the replica's network namespace:
`docker run --rm --network container:<replica> alpine wget -qO- http://127.0.0.1:8080/metrics`.

## Dev stubs

`cmd/devstubs` (code in `internal/devstubs`) stands in for best-practices, auth-company and file-service, on one port.
It follows the routes, status codes and error envelope of their contracts (`docs/design.md` §3.2), keeps files in
memory, and answers from the fixtures in `internal/devstubs/fixtures/`:

| Request | Answer |
|---|---|
| guideline `LINKEDIN`, `INSTAGRAM`, `TIKTOK`, `WEB` at `v2` (and `LINKEDIN` `v1`, inactive) | `200` |
| guideline `LINKEDIN` `v9` | another version (`GUIDELINE_VERSION_MISMATCH`) |
| profile `company_001` at `brand_v3` (current) or `brand_v2`; `company_002` at `brand_v1` | `200` |
| profile `company_003` at `brand_v1` | the profile of `company_002` (`TENANT_MISMATCH`) |
| any other guideline or profile | `404` |
| upload `POST /internal/v1/files` | `201`, then `200` with the same `fileId` for the same `(companyId, taskId, run, kind)` |
| `GET /internal/v1/files/{fileId}/content?companyId=…` | the file with its ownership headers; `404` for another company |
| `GET /dev/files` (stub only) | metadata of every stored file |

Internal routes answer `404` to requests carrying `X-Forwarded-For` or `X-Forwarded-Host`, like the real services.

```sh
make stubs                                        # go run ./cmd/devstubs -addr 127.0.0.1:8090
curl -s localhost:8090/dev/files | jq
curl -s 'localhost:8090/internal/v1/files/<fileId>/content?companyId=company_001'
```

## Development

| Command | What it does |
|---|---|
| `make check` | All checks required before a commit: `fmt-check`, `vet`, `lint`, `test`, `secrets` |
| `make test` | Unit tests with the race detector |
| `make docker-build` | Build the container image |
| `make dev-up` / `make dev-workers` / `make dev-down` | Dev broker alone / broker + 3 worker containers / stop everything |
| `make stubs` | Dev stubs of best-practices, auth-company and file-service on `127.0.0.1:8090` |
| `make lint` | golangci-lint (config in `.golangci.yml`) |
| `make secrets` | gitleaks scan of this folder (config in `.gitleaks.toml`) |
| `make vuln` | govulncheck on dependencies |
| `make fmt` | Format the code |

CI runs the same checks on every push that touches this folder (`.github/workflows/generation-worker.yml`).

## Project layout

```
cmd/generation-worker/   entrypoint (sub-commands: run, healthcheck, version, help)
cmd/publish-task/        dev tool: publish a task message (GW_PUBLISH_AMQP_URL)
cmd/devstubs/            dev tool: stubs of best-practices, auth-company and file-service
contracts/               JSON Schemas and examples of the RabbitMQ messages (shared with the other teams)
docs/design.md           design: responsibilities, messages, flows, reliability, security
internal/buildinfo/      version metadata injected at build time
internal/app/            wiring and lifecycle: task log, health and metrics server, RabbitMQ, consumers, pruner
internal/client/         HTTP clients of best-practices, auth-company and file-service (limits, error mapping, tenant checks)
internal/config/         environment configuration, validation, time model
internal/devstubs/       the dev stubs (fixtures, in-memory files), also used by tests
internal/domain/         task and result messages, validation, asset catalogue, error codes, generation inputs
internal/llm/            provider interface, simulator, prompt, output checks and repair, Markdown rendering
internal/messaging/      RabbitMQ connection, confirmed publisher, consumer, topology check
internal/store/          SQLite task log shared by the replicas (idempotency, retention)
internal/task/           processing protocol: record → publish (confirmed) → ack, replays, retries, poison messages
internal/observability/  structured logging, Prometheus metrics, health probes (checks injected by app)
deploy/                  compose service for the team; dev RabbitMQ definitions (local copies)
```

## Conventions

- Code, comments, docs and commit messages are in English. Commits use Conventional Commits with the scope `generation-worker`.
- Never commit secrets. `.env` files are git-ignored, and `.env.example` documents the variables.
