# Campaign Generation Worker

Part of the **Brightfield** platform (see the Software Architecture Document).

The generation worker has two jobs, and no public API:

1. **Text generation (FR8)**: it consumes `campaign.generation`. Each message asks for one text asset, for example a LinkedIn post. The worker:
   - builds the prompt from the brief analysis, the brand profile and the channel guideline,
   - calls the LLM,
   - stores the asset through the File Service,
   - reports the outcome on `campaign.results`.
2. **Packaging (FR11)**: it consumes `campaign.package`. It assembles the campaign ZIP and its `manifest.json`, then stores them and reports the outcome.

> Status: walking skeleton. `run` connects to RabbitMQ, checks the topology and consumes both task queues through the
> processing protocol (task log, confirmed results, retries, dead-lettering). Text generation and packaging are not wired
> yet: valid tasks fail with `INTERNAL_ERROR` (not retried), invalid ones with `INVALID_MESSAGE`.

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
```

Local run against the dev broker (`deploy/rabbitmq/README.md` explains how to get the definitions):

```sh
make dev-up                                     # RabbitMQ with the shared definitions (demo delays)
GW_AMQP_HOST=localhost GW_AMQP_USER=generation-worker GW_AMQP_PASSWORD=<dev password> \
GW_DB_PATH=./data/generation.db GW_TIME_SCALE=60 \
GW_BEST_PRACTICES_URL=http://localhost:8081 GW_AUTH_COMPANY_URL=http://localhost:8082 GW_FILE_SERVICE_URL=http://localhost:8083 \
  ./bin/generation-worker run
GW_PUBLISH_AMQP_URL=amqp://generation-worker:<dev password>@localhost:5672/ \
  go run ./cmd/publish-task -file contracts/examples/campaign.generation.requested.json -via-retry
GW_TEST_AMQP_URL=amqp://generation-worker:<dev password>@localhost:5672/ make test-integration
```

## Configuration

The worker reads environment variables only. Every variable starts with `GW_`, except `OPENAI_API_KEY`. `.env.example` lists all of them with their defaults. An invalid configuration stops the worker at startup, and the error lists every problem it found.

| Variable | Default | Description |
|---|---|---|
| `GW_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `GW_TIME_SCALE` | `1` | Divides the provider-related durations (`60` in the demo) |
| `GW_CONCURRENCY` | `1` | Prefetch per consumer (1–64) |
| `GW_HTTP_ADDR` | `:8080` | Health and metrics server |
| `GW_SHUTDOWN_GRACE` | `30s` | Time allowed for in-flight tasks at shutdown |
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
| `GW_HTTP_RESPONSE_HEADER_TIMEOUT` | `5s` | Internal HTTP calls: wait for the response headers |
| `GW_HTTP_TRANSFER_TIMEOUT` | `20s` | Upload or download of one file |
| `GW_LLM_PROVIDER` | `simulated` | `simulated` or `openai` |
| `GW_LLM_TIMEOUT` | `180s` | One LLM call (scaled) |
| `GW_LLM_TIMEOUT_MIN` | `6s` | Floor of the scaled LLM timeout (≥ 2 × the simulator's 3 s max latency) |
| `GW_BREAKER_OPEN_DURATION` | `30s` | How long the circuit breaker stays open (scaled) |
| `GW_SIM_CONTROL_FILE` | `/data/sim-control.json` | Runtime control of the simulator |
| `OPENAI_API_KEY` | required with `openai` | OpenAI API key |
| `GW_OPENAI_MODEL` | required with `openai` | OpenAI model name |
| `GW_TEXT_TASK_DEADLINE` | `10m` | One text attempt, end to end (scaled) |
| `GW_TEXT_TASK_DEADLINE_MIN` | `30s` | Floor of the scaled text deadline |
| `GW_PACKAGE_TASK_DEADLINE` | `120s` | One packaging attempt (not scaled) |

The scaled values are logged at startup under `config.effective`. At startup, the worker also checks that the text deadline is longer than 2 LLM calls (generation and repair) plus 3 internal HTTP calls.

Logs are JSON on stdout. Every line has `timestamp` (UTC), `level`, `message`, `service`, `replica` and `version`. Secrets are never logged: the AMQP URL is masked, and the OpenAI key only shows up as `openaiKeySet`.

## Development

| Command | What it does |
|---|---|
| `make check` | All checks required before a commit: `fmt-check`, `vet`, `lint`, `test`, `secrets` |
| `make test` | Unit tests with the race detector |
| `make lint` | golangci-lint (config in `.golangci.yml`) |
| `make secrets` | gitleaks scan of this folder (config in `.gitleaks.toml`) |
| `make vuln` | govulncheck on dependencies |
| `make fmt` | Format the code |

CI runs the same checks on every push that touches this folder (`.github/workflows/generation-worker.yml`).

## Project layout

```
cmd/generation-worker/   entrypoint (sub-commands: run, version, help)
cmd/publish-task/        dev tool: publish a task message (GW_PUBLISH_AMQP_URL)
contracts/               JSON Schemas and examples of the RabbitMQ messages (shared with the other teams)
docs/design.md           design: responsibilities, messages, flows, reliability, security
internal/buildinfo/      version metadata injected at build time
internal/app/            wiring and lifecycle: task log, RabbitMQ, consumers, pruner
internal/config/         environment configuration, validation, time model
internal/domain/         task and result messages, validation, asset catalogue, error codes, generation inputs
internal/llm/            provider interface, simulator, prompt, output checks and repair, Markdown rendering
internal/messaging/      RabbitMQ connection, confirmed publisher, consumer, topology check
internal/store/          SQLite task log shared by the replicas (idempotency, retention)
internal/task/           processing protocol: record → publish (confirmed) → ack, replays, retries, poison messages
internal/observability/  structured logging (later: metrics, health)
```

## Conventions

- Code, comments, docs and commit messages are in English. Commits use Conventional Commits with the scope `generation-worker`.
- Never commit secrets. `.env` files are git-ignored, and `.env.example` documents the variables.
