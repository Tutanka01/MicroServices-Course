# File Service

The File Service is the **only** Brightfield component that touches the object storage
(MinIO), as decided in the Software Architecture Document (ADR-06). It:

- stores campaign briefs, generated assets, campaign packages and company logos,
  one prefix per company, encrypted at rest (SSE-S3);
- streams files back to internal services (analysis, generation and media workers);
- serves personal download links that expire after 15 minutes (FR12, BR8);
- deletes files for compensation, retention (30 days) and company closure (BR8).

> Status: early scaffolding. Only the command skeleton exists.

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

## Layout

```
cmd/file-service/     entry point (run, version)
internal/buildinfo/   version metadata injected at build time
internal/domain/      file kinds, rules, identifiers, content sniffing
```

## Conventions

- Code, comments, docs and commit messages are in English. Commits use Conventional Commits
  with the scope `file-service`.
- Never commit secrets. `.env` files are git-ignored.
