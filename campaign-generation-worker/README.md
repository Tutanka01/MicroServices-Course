# Campaign Generation Worker

Part of the **Brightfield** platform (see the Software Architecture Document).

The generation worker has two jobs, and no public API:

1. **Text generation (FR8)**: it consumes `campaign.generation`. Each message asks for one text asset, for example a LinkedIn post. The worker:
   - builds the prompt from the brief analysis, the brand profile and the channel guideline,
   - calls the LLM,
   - stores the asset through the File Service,
   - reports the outcome on `campaign.results`.
2. **Packaging (FR11)**: it consumes `campaign.package`. It assembles the campaign ZIP and its `manifest.json`, then stores them and reports the outcome.

> Status: early scaffolding. The `run` command is not implemented yet.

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
docs/design.md           design: responsibilities, messages, flows, reliability, security
internal/buildinfo/      version metadata injected at build time
```

## Conventions

- Code, comments, docs and commit messages are in English. Commits use Conventional Commits with the scope `generation-worker`.
- Never commit secrets. `.env` files are git-ignored, and `.env.example` documents the variables.
