# MinIO (dev stack)

`docker-compose.dev.yml` starts MinIO for the File Service, then a one-shot `minio-init` container that runs
[`init.sh`](init.sh) with the `mc` client:

1. creates the bucket `brightfield-files`;
2. sets its default encryption to SSE-S3 (an object written without the SSE header is still encrypted, D13);
3. creates the user `file-service` with the policy `file-service-rw`: only `s3:GetObject`, `s3:PutObject`,
   `s3:DeleteObject`, `s3:AbortMultipartUpload` on `brightfield-files/*` and `s3:ListBucket` on
   `brightfield-files` (D14). The service never gets the root credentials and never creates its bucket.
   `s3:AbortMultipartUpload` lets a failed upload over 16 MiB (sent in parts) discard its parts at once;
   MinIO also drops incomplete uploads by itself after 24 h, which covers a crash of the service;
4. dev only: creates an empty bucket `brightfield-other`, used by the integration tests to check that the
   `file-service` user cannot touch another bucket.

The script is idempotent: it runs on every `make dev-up`.

## Secrets: generated locally, never committed

No credential or key is committed, not even a dev one. `make dev-env` (also run by `make dev-up` when needed)
calls [`gen-dev-env.sh`](gen-dev-env.sh), which writes random values with `openssl rand` into
`deploy/minio/dev.env` (mode 600, git-ignored, allow-listed in `.gitleaks.toml`):

| Variable | Used by |
|---|---|
| `MINIO_ROOT_USER`, `MINIO_ROOT_PASSWORD` | MinIO and `minio-init` only |
| `MINIO_KMS_SECRET_KEY` | MinIO only: static KMS key of the demo (`<name>:<base64 of 32 bytes>`), enables SSE-S3 |
| `FS_MINIO_ACCESS_KEY` (`file-service`), `FS_MINIO_SECRET_KEY` | `minio-init` (creates the user), the integration tests, and the service itself |

The values are never printed. Compose reads the file with `--env-file` (each container only receives the
variables it needs), and `make test-integration` sources it in its recipe. To run the service locally
against the dev stack, copy `FS_MINIO_SECRET_KEY` from this file into your `.env` yourself.

The generator never overwrites an existing file: the data volume depends on these values (the KMS key
encrypts the stored objects). If you delete `dev.env`, also delete the volume with `make dev-clean`,
otherwise MinIO cannot decrypt what it stored.

## Commands

```sh
make dev-up            # generate dev.env if missing, start MinIO, run minio-init
make test-integration  # integration tests, as the file-service user, over plain HTTP
make dev-down          # stop and remove the containers, keep the data volume
make dev-clean         # same, and delete the data volume
```

Ports, on `127.0.0.1` only: S3 API `9000` (`FS_DEV_MINIO_PORT`), console `9001` (`FS_DEV_MINIO_CONSOLE_PORT`).
The console accepts the root credentials of `dev.env`.

## Images

The official `minio/minio` and `minio/mc` images are no longer published (Docker Hub and quay.io no longer
serve them). The stack uses the community-maintained builds `pgsty/minio` and `pgsty/mc`, pinned to an exact
release tag (see `docker-compose.dev.yml`). Check that a new tag is pullable before changing it.

## For the global compose file

- MinIO needs `MINIO_KMS_SECRET_KEY` (SSE-S3 does not work without a KMS) in addition to the root credentials.
- Run `minio-init` once MinIO is healthy (`depends_on: condition: service_healthy`) and make the
  file-service wait for it with `condition: service_completed_successfully`.
- Do not run `minio-init` with `docker compose up --wait`: it counts the exited one-shot container as a
  failure. `make dev-up` runs it with `docker compose run --rm`.
- Plain HTTP between the file-service and MinIO is fine: SSE-S3 is accepted without TLS (only SSE-C requires
  TLS); `TestIntegrationSSES3OverPlainHTTP` checks it.
- Unset `FS_DEV_OTHER_BUCKET` outside the dev stack.
