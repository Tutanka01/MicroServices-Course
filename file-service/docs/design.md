# File Service — Design Notes

> Shareable summary for the team. Full contract: [`openapi.yaml`](openapi.yaml) (OpenAPI 3.1).
> Owner: Mohamad. Status: **contract proposal, 2026-12-02** — endpoints are coded against this
> document, so please answer the "What we need from you" section (§11) before they are.

## 1. Scope

The File Service is the **only** component that touches the object storage (MinIO, SAD ADR-06).
It implements the `IFiles` interface of the SAD (Table 9): store, describe, stream, link, delete.

| Does | Does not |
|---|---|
| Stores briefs, generated assets, campaign packages and company logos, one prefix per company, encrypted at rest (SSE-S3). | Know campaigns, jobs or tasks: it only stores their IDs as **labels**, to delete by task or campaign. The campaign-manager stays the source of truth. |
| Re-checks size limits and content type (magic bytes) on every write, as defence in depth. | Parse documents or do the business validation of a brief (campaign-manager, `brief_validation.py`). |
| Streams files to internal services; serves personal download links (FR12, 15 min). | Consume or publish RabbitMQ messages: `IFiles` is synchronous REST. |
| Deletes files for compensation, campaign deletion, retention (30 days) and company closure (BR8). | Apply the 60 uploads/hour quota (campaign-manager) or the per-user rate limit (Traefik). |

Out of scope: virus scanning, thumbnails, versioning, resumable uploads, presigned MinIO URLs,
byte quotas per company, listing endpoints for the frontend.

## 2. Endpoints and who calls what

Base URL on the backend network: `http://file-service:8080`. Only `/api/v1/files/*` is routed by
Traefik. Every response carries `X-Correlation-ID` (copied from the request when it matches
`^[A-Za-z0-9._:-]{1,128}$`, else a new UUID — this accepts every ID the campaign-manager produces).

| Endpoint | Purpose (SAD) | Caller | Success |
|---|---|---|---|
| `POST /internal/v1/files?companyId&kind&campaignId&taskId&run&filename` | store a file (`storeObject`), **raw body** | campaign-manager (`brief`), generation-worker (`asset`, `package`), media-worker (`asset`) | `201` new, `200` idempotent replay |
| `GET /internal/v1/files/{fileId}?companyId` | metadata (`getFileReference`) | auth-company (logo check), any worker | `200` |
| `GET /internal/v1/files/{fileId}/content?companyId` | stream the bytes (`Range` supported) | analysis-worker (brief), generation-worker (assets for the ZIP) | `200` / `206` |
| `POST /internal/v1/files/{fileId}/download-links` body `{companyId, userId}` | personal link (`createDownloadLink`) | campaign-manager (`GET /campaigns/{id}/package`) | `201 {url, expiresAt}` |
| `DELETE /internal/v1/files?companyId&taskId[&run]` or `?companyId&campaignId` | `deleteObjects` | campaign-manager (compensation, campaign deletion) | `200 {deleted}` |
| `DELETE /internal/v1/companies/{companyId}/files` | account closed (BR8) | auth-company | `202 {deleted}` |
| `GET` / `HEAD /api/v1/files/{fileId}/download[?token=…]` | FR12 download | browser | `200` / `206` |
| `POST /api/v1/files/logos[?filename=]` | logo upload (D11), **raw body** | browser | `201` |
| `GET /health/live`, `GET /health/ready`, `GET /metrics` | SAD Table 12, §4.5 | Docker healthcheck, Prometheus | `200` |

Upload response (`StoredFile`), also the body of a replay:

```json
{ "fileId": "file_k3j5mfrggzdfmztwq2lknnwg23", "companyId": "a7d4e2b1-1c3f-4b5a-8e9d-2f6c0b1a3d45",
  "kind": "asset", "contentType": "text/markdown", "sizeBytes": 1834,
  "sha256": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08", "createdAt": "2026-12-02T10:15:00Z" }
```

`GET …/{fileId}` returns the same fields plus `campaignId`, `taskId`, `run`, `filename` (each
absent when not set). `GET …/content` adds the headers `X-Company-Id`, `X-Campaign-Id`,
`X-Task-Id` (absent when not set), `X-Content-SHA256`, `ETag` (quoted SHA-256), `Content-Type`,
`Content-Length`.

**Identifiers.** `fileId` = `file_` + 26 lowercase base32 characters (128 random bits, regex
`^file_[a-z2-7]{26}$`). `companyId`, `campaignId`, `taskId`, `userId` must match
`^[A-Za-z0-9_-]{1,64}$` (UUIDs and `cmp_<hex>` / `task_<hex>` IDs fit). Otherwise `400`.

## 3. File kinds and rules

`kind` is the **file category** (SAD Table 9: brief / asset / package, plus `logo`). It is not
the asset kind (`POST`, `CAPTION`…) of the RabbitMQ results.

| `kind` | Written by | `campaignId` | `taskId` + `run` | Max size | Allowed `Content-Type` | Retention |
|---|---|---|---|---|---|---|
| `brief` | campaign-manager | required | **forbidden** | 20 MiB (BR2) | `application/pdf`, DOCX, PPTX, `text/plain`, `text/markdown` | 30 days |
| `asset` | generation-worker, media-worker | required | required | 100 MiB | `text/markdown`, `image/png`, `image/jpeg`, `image/webp`, `video/mp4` | 30 days |
| `package` | generation-worker | required | required | 200 MiB | `application/zip` | 30 days |
| `logo` | browser (`/api/v1/files/logos`) | **forbidden** | **forbidden** | 2 MiB | `image/png`, `image/jpeg` (no SVG: scripts) | until company closure |

- A label that the kind does not use is refused (`400`), it is not silently ignored.
- `Content-Type` parameters (`; charset=utf-8`) are ignored. Accepted aliases, stored under the
  canonical type: `text/x-markdown`, `image/jpg`, `image/pjpeg`, `application/x-zip-compressed`.
- The first bytes must match the type: `%PDF-`; `PK\x03\x04` for DOCX/PPTX/ZIP; PNG, JPEG, WebP
  magic numbers; `ftyp` at offset 4 for MP4; valid UTF-8 without NUL for text. Same rules as the
  campaign-manager. An empty body is refused (`400`).
- `filename` (optional) is display-only: last path element, control characters and `"` replaced
  by `_`, cut to 255 bytes. It never appears in a storage path (object key =
  `companies/{companyId}/{kind}/{fileId}`).

## 4. Error model

Same envelope as the campaign-manager (SAD §3.3):

```json
{ "error": { "code": "RESOURCE_NOT_FOUND", "message": "File not found." }, "correlationId": "c0a8-41f2-job_789" }
```

| HTTP | `error.code` | When | Retry? |
|---|---|---|---|
| 400 | `VALIDATION_ERROR` | missing/invalid parameter or label, unknown `kind`, bad ID, `run` < 1, missing `Content-Type`, empty file, body shorter than `Content-Length` | no |
| 400 | `CHECKSUM_MISMATCH` | `X-Content-SHA256` given and different from the received bytes | yes (resend) |
| 401 | `INVALID_TOKEN` | missing, expired, forged JWT or download token — one answer for all | no |
| 403 | `INSUFFICIENT_ROLE` | `platform_admin` on company files (BR9) | no |
| 404 | `RESOURCE_NOT_FOUND` | unknown file, **file of another company**, file not `AVAILABLE`; internal route reached through Traefik | no |
| 409 | `CONFLICT` | same idempotency key currently being uploaded elsewhere | **yes**, with backoff |
| 411 | `LENGTH_REQUIRED` | upload without `Content-Length` (chunked) | no |
| 413 | `FILE_TOO_LARGE` | `Content-Length` above the limit of the kind, refused before any byte is read (the service never reads more than `Content-Length`) | no |
| 415 | `UNSUPPORTED_FILE_TYPE` | type not allowed for the kind, or bytes do not match it | no |
| 500 | `INTERNAL_ERROR` | anything else; generic message | yes (bounded) |
| 503 | `SERVICE_UNAVAILABLE` | MinIO or SQLite down, or upload not finished within 60 s; header `Retry-After: 5` | **yes** |

Rules: branch on `error.code`, never on `message`. Messages never contain bucket names, object
keys, SQL or stack traces. `401` responses also carry `WWW-Authenticate: Bearer`. An unknown route
answers `404 RESOURCE_NOT_FOUND` and a wrong method `405 METHOD_NOT_ALLOWED` (with `Allow`), in the
same envelope. Three answers come from Go's `net/http` itself, with a plain-text body and no
`X-Correlation-ID`: `416` (bad `Range`), `431` (headers over 16 KiB) and the `400` of a request
that is not valid HTTP. A failure after the first bytes of a download cannot change the status:
the connection is aborted, so the client sees a broken transfer.

Limits worth knowing:
- A download is cut after **10 minutes** (write deadline), so that a client that stops reading does
  not hold a connection for ever. It supports `Range`: a slow client resumes where it stopped.
- An upload over 16 MiB is sent to MinIO in parts and uses up to 16 MiB of memory while it runs.
- A deletion does not stop an upload in flight for the same key: that upload ends with `409`. If its
  caller then sends the file again, or sends it after the deletion, a new file is created that nobody
  references; it is removed by the 30-day retention or by the deletion of its campaign. The
  campaign-manager should compensate a task only once the task is final, and a worker must stop
  uploading for a run that has a final result.

## 5. Upload flow and idempotency (D3, D6)

Uploads send the **raw bytes as the request body** (D3), metadata in the query string,
`Content-Length` required, `Content-Type` = the real type, `X-Content-SHA256` optional but
recommended. Python: `httpx.post(url, params={...}, content=data_or_file, headers={...})`.
Go: `http.NewRequest("POST", u, f)` with `req.ContentLength` set. **Not multipart.**

```mermaid
sequenceDiagram
    participant C as Caller (CM / worker)
    participant F as file-service
    participant D as SQLite (file_db)
    participant M as MinIO
    C->>F: POST /internal/v1/files?… (raw body, Content-Length)
    F->>F: validate params, labels, Content-Type, Content-Length ≤ limit
    alt taskId given
        F->>D: find live file by (companyId, taskId, run, kind)
        D-->>F: AVAILABLE → 200 same fileId (stop)<br/>PENDING (fresh) → 409 CONFLICT (stop)
    end
    F->>D: INSERT status=PENDING (unique index guards the race)
    F->>F: peek first bytes → check content type
    F->>M: PutObject(stream, size, SSE-S3) with SHA-256 computed on the fly
    F->>F: actual size == Content-Length, SHA-256 == header (if any)
    F->>D: UPDATE status=AVAILABLE
    F-->>C: 201 {fileId, companyId, sizeBytes, sha256, …}
```

**Idempotency rule (D6).** For `asset` and `package`, the key is
**`(companyId, taskId, run, kind)`** among live files:

- key already `AVAILABLE` → `200` with the **same `fileId`**; the body is not read. A redelivered
  task therefore never creates a second file. The body is *not* compared: same key = same file.
- key `PENDING` (another replica is uploading) → `409 CONFLICT`: retry with backoff. If the other
  uploader crashed, its row is taken over after `FS_PENDING_TIMEOUT` (15 min, 2 min in the demo).
- key deleted (compensation) → a new upload creates a new file.
- a new `run` of the same task is a new key → a new file.
- `brief` and `logo` have no `taskId` → **never deduplicated**: each call creates a file.

Any failure after the `INSERT` removes the object and the `PENDING` row, then answers the error:
nothing half-written stays behind, and the same call can simply be retried. Callers must check
that the echoed `companyId` is the one they sent.

## 6. File states and visibility (D5)

```mermaid
stateDiagram-v2
    [*] --> PENDING: row inserted, upload starts
    PENDING --> AVAILABLE: bytes stored and checked
    PENDING --> [*]: upload failed (row and object removed)
    PENDING --> DELETING: abandoned (crash), or deleted while uploading
    AVAILABLE --> DELETING: compensation, retention, campaign or company deletion
    DELETING --> DELETED: object removed from MinIO
    DELETED --> [*]
```

**Only `AVAILABLE` files are visible.** A `PENDING`, `DELETING` or `DELETED` file answers `404`
on every read route, exactly like an unknown file or a file of another company. So a file killed
mid-upload (E3) can never be read, and a deleted file disappears at once even if its object is
removed later by the janitor.

Deletions: `DELETE /internal/v1/files` (by `taskId`[+`run`] or by `campaignId`), and
`DELETE /internal/v1/companies/{id}/files` are **idempotent** (second call → `{"deleted": 0}`,
unknown IDs → `0`, never `404`). The janitor (every `FS_JANITOR_INTERVAL`, in each replica) moves
`brief`/`asset`/`package` files older than `FS_RETENTION` (30 days) to `DELETING`, removes
abandoned `PENDING` uploads, and retries pending object deletions.

## 7. Download links (D10, FR12)

```mermaid
sequenceDiagram
    participant B as Browser
    participant T as Traefik
    participant CM as campaign-manager
    participant F as file-service
    B->>T: GET /api/v1/campaigns/{id}/package (user JWT)
    T->>CM: forward
    CM->>F: POST /internal/v1/files/{packageFileId}/download-links {companyId, userId} (from the JWT)
    F-->>CM: 201 {url: "/api/v1/files/{id}/download?token=…", expiresAt}
    CM-->>B: {url, expiresAt}
    B->>T: GET /api/v1/files/{id}/download?token=… (plain link)
    T->>F: forward
    F->>F: verify token (HS256, aud, exp, fid == id), file AVAILABLE and same company
    F-->>B: 200 bytes, Content-Disposition: attachment
```

- The token is an HS256 JWT signed and verified **only** by the File Service
  (`aud=brightfield-file-download`), bound to one file, one company and one user, valid **15 min**
  (not scaled in the demo). It is opaque to everyone else. It goes in `?token=` because a browser
  link cannot send `Authorization`.
- The `url` is **relative** (same origin as the frontend): use it as is.
- Alternatively the route accepts `Authorization: Bearer <user JWT>` (`marketing_user` only).
  If `?token=` is present, only the token is checked. A user JWT is never accepted as a download
  token and vice versa.
- Download response headers: `Content-Disposition: attachment; filename="…"; filename*=UTF-8''…`,
  `X-Content-Type-Options: nosniff`, `Cache-Control: private, no-store`,
  `Content-Security-Policy: sandbox; default-src 'none'`, `Referrer-Policy: no-referrer`.
  `HEAD` and `Range` work. Each download is logged (`event=file_downloaded`, IDs only, never the token).

## 8. Logo upload (D11)

1. The browser sends `POST /api/v1/files/logos?filename=logo.png` with the user JWT, the image as
   the **raw body** and `Content-Type: image/png` or `image/jpeg` (max 2 MiB). `companyId` comes
   from the JWT. `platform_admin` → `403`.
2. → `201` with the `fileId`.
3. The browser calls `PUT /api/v1/company/profile` (auth-company) with `logoFileId`.
4. auth-company calls `GET /internal/v1/files/{logoFileId}?companyId=…` and accepts it only if the
   answer is `200` **and** `kind == "logo"`.

Logos are kept until the company is closed. A replaced logo is not deleted (small, accepted).

## 9. Security rules and accepted risks

- **Tenant isolation (S1, BR1)**: every query filters by `companyId`; another company's file →
  `404`, never `403`. On public routes `companyId` comes only from the token.
- **User JWT (S2)**: exactly `JWT_CONTRACT.md` §6 — RS256 only, `iss=brightfield-auth`,
  `aud=brightfield-api`, `kid=auth-key-1` compared only, required claims
  `exp iat iss aud userId companyId role`, platform company with a non-admin role → `401`.
- **Encryption at rest (S3)**: SSE-S3 on every write + bucket default encryption; dedicated MinIO
  user restricted to the bucket `brightfield-files`.
- **Content safety**: allow-list + magic bytes, no SVG, downloads always `attachment` + `nosniff`
  + sandbox CSP, filenames sanitised, object keys never contain user input.
- **Limits**: per-kind body limit enforced while streaming, headers ≤ 16 KiB, JSON bodies ≤ 16 KiB.
- **Logs**: IDs only — never the query string (it can hold a token), file content or `Authorization`.

| Accepted risk (MVP) | Compensation / production fix |
|---|---|
| No service-to-service auth on `/internal/*` (D12, same as the rest of the team) | Traefik routes only `/api/v1/files`; `/internal/*` answers `404` to any request carrying `X-Forwarded-For`/`X-Forwarded-Host`; production: mTLS or service token |
| Download token in the URL | 15 min TTL, bound to one file and one user, `Referrer-Policy: no-referrer`, Traefik access log without query string |
| Token reusable until expiry (not single use) | short TTL; production: `jti` stored for single use |
| Static KMS key in the demo | production: real KMS |
| SQLite shared by 2 replicas on one host (ADR-03) | production: PostgreSQL |

## 10. Configuration (env, prefix `FS_`)

| Variable | Default | Demo | Notes |
|---|---|---|---|
| `FS_HTTP_ADDR` | `:8080` | | one port for everything (D16) |
| `FS_LOG_LEVEL` | `info` | | JSON logs |
| `FS_DB_PATH` | `/data/file.db` | | volume `file_db` |
| `FS_MINIO_ENDPOINT` | `minio:9000` | | |
| `FS_MINIO_ACCESS_KEY` / `FS_MINIO_SECRET_KEY` | required | from `.env` | secrets |
| `FS_MINIO_BUCKET` | `brightfield-files` | | |
| `FS_MINIO_USE_TLS` | `false` | | internal network |
| `FS_JWT_PUBLIC_KEY_PATH` | required | `/run/keys/jwt_public.pem`, mounted read-only | auth public key (PEM), same file for all services |
| `FS_DOWNLOAD_TOKEN_SECRET` | required, ≥ 32 bytes | from `.env` | secret, File Service only |
| `FS_DOWNLOAD_LINK_TTL` | `15m` | `15m` | not scaled (D17) |
| `FS_RETENTION` | `720h` (30 days) | `12h` | BR8 |
| `FS_JANITOR_INTERVAL` | `1h` | `1m` | |
| `FS_PENDING_TIMEOUT` | `15m` | `2m` | must stay above the upload deadline |
| `FS_MAX_BRIEF_BYTES` / `FS_MAX_ASSET_BYTES` / `FS_MAX_PACKAGE_BYTES` / `FS_MAX_LOGO_BYTES` | 20 / 100 / 200 / 2 MiB | | §3 |

The service refuses to start on a missing or invalid value.

## 11. What we need from you

Please answer in the team channel or on this file; we log every answer in our implementation plan.

**campaign-manager**
- Upload briefs with `POST /internal/v1/files?companyId=…&kind=brief&campaignId=…&filename=…`,
  raw body (the validated bytes from memory), store the returned `fileId` in `briefs.file_id`.
- Send the **canonical `Content-Type` derived from the validated extension**, not the browser's
  (`.pdf→application/pdf`, `.docx→…wordprocessingml.document`, `.pptx→…presentationml.presentation`,
  `.txt→text/plain`, `.md→text/markdown`). Browsers often send `application/octet-stream`, which we refuse (`415`).
- `GET /campaigns/{id}/package`: call `POST …/download-links` with the caller's `companyId` and
  `userId` and return `{url, expiresAt}` unchanged. Is that OK?
- Compensation: `DELETE /internal/v1/files?companyId=…&taskId=…&run=…` (always send `run`); retry on
  timeout, it is idempotent. Do you delete campaigns (`?campaignId=`)? If not, we drop it from the MVP.
- Handle `503` (respect `Retry-After`) and send `X-Correlation-ID`. Do not forward the user JWT to
  `/internal/*` (ignored).
- `briefs.analysis_file_id` exists in your model, but CM-D6 says the analysis lives in the CM. Is it
  still used? There is no `kind` for analysis results today.
- Please forward your 11 earlier File Service questions so we answer each one.

**analysis-worker (Alfredo)** — agreed 2026-12-03
- Reads the brief with `GET /internal/v1/files/{briefFileId}/content?companyId=…`, streamed.
  Please check `X-Company-Id` (and `X-Campaign-Id`) against the task.
- Uploads nothing to the File Service: following CM-D6, the summary travels only in the
  `campaign.task.succeeded` message. This waits for the campaign-manager answer about
  `briefs.analysis_file_id`.

**generation-worker**
- Switch uploads from multipart to **raw body** (D3); send `X-Content-SHA256`; check the echoed
  `companyId`; treat `200` as success (replay) and `409`/`503` as retryable.
- Package assets: read them with `GET …/content` and check `X-Company-Id`, `X-Campaign-Id`,
  `X-Task-Id`. Limits: asset 100 MiB, package 200 MiB.
- `image/webp` is an allowed asset type: the ZIP extension allow-list (§5.7 of your plan) has no
  `.webp` entry yet.

**media-worker (Laila)** — agreed 2026-12-03
- Uploads with `POST /internal/v1/files?companyId&kind=asset&campaignId&taskId&run`: raw body (not
  multipart), headers `Content-Type`, `Content-Length` and `X-Content-SHA256`. One file per
  `(taskId, run)`; a retry of the same run returns the same `fileId` (`200` replay, `201` new).
- Types `image/png`, `image/jpeg`, `image/webp`, `video/mp4`; limit 100 MiB, checked by the
  media-worker before the upload.
- Copies `contentType` and `sizeBytes` from our answer into its result message (the ZIP needs them).
- No maximum video duration here: the File Service only checks size and type (magic bytes) and
  never decodes media. A duration limit, if any, belongs to the media-worker.

**auth-company** — agreed 2026-12-03
- On `PUT /api/v1/company/profile` with a `logoFileId`: calls
  `GET /internal/v1/files/{logoFileId}?companyId=<companyId of the JWT>` and accepts only `200`
  with `kind == "logo"`. `404` or another kind → `400 VALIDATION_ERROR`, without saying whether the
  file exists elsewhere. `503` or timeout → `503`, nothing saved.
- Company closure: auth-company will call `DELETE /internal/v1/companies/{companyId}/files`
  (idempotent). Its closure endpoint is not in the SAD yet, so this call is out of the MVP on its
  side. Our endpoint stays.
- JWT contract: we implement §6 as written (RS256, `iss`, `aud`, `kid`, platform company → 401,
  404 for another company). Each service keeps its own variable prefix, so ours stays
  `FS_JWT_PUBLIC_KEY_PATH`. All services read the same PEM file, mounted read-only by docker
  compose at `/run/keys/jwt_public.pem`.

**frontend** (no written answer yet; its branch already sends the logo as a raw body)
- Logo: `POST /api/v1/files/logos?filename=<name>` with `fetch`, `body: file` (the `File` object,
  **not `FormData`**), `Content-Type: file.type`, `Authorization: Bearer …`; then `PUT /company/profile`
  with `logoFileId`. Accept only PNG/JPEG ≤ 2 MiB client-side to avoid useless uploads.
- Package: use the `url` returned by `GET /campaigns/{id}/package` as a plain link (`<a href>`); it
  expires after 15 min, so fetch it when the user clicks, not when the page loads.
- Branch on `error.code` (`401` → login again, `404` → "file no longer available").

**gateway / compose owner**
- Traefik: route only `PathPrefix(/api/v1/files)` to `file-service` (never `/internal`), keep
  the default `X-Forwarded-*` headers, and disable query strings in access logs (tokens).
- Who owns the global `docker-compose.yml`, `MINIO_KMS_SECRET_KEY` and the `minio-init` container?
  We provide the service snippet (2 replicas, networks `backend` + `data`, volume `file_db`,
  healthcheck via the binary's `healthcheck` sub-command).
