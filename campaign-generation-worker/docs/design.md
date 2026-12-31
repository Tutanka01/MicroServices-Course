# Generation Worker — Design

> Status: draft for team review. Items marked **(pending)** still need agreement with the owner of
> another service. Reference: Brightfield Software Architecture Document (SAD), sections 2.4, 3.5–3.6 and 4.

## 1. Purpose

The generation worker does the heavy, slow work behind a campaign launch. It has **no public API**.

| Responsibility | Input queue | Output |
|---|---|---|
| **Text generation** (FR8): write one text asset per task with an LLM | `campaign.generation` | Markdown file stored via file-service, result on `campaign.results` |
| **Packaging** (FR11): assemble the campaign ZIP and its manifest | `campaign.package` | ZIP stored via file-service, result on `campaign.results` |

The worker owns neither the job state nor the files:
- The **campaign-manager** owns job state and is the single source of truth.
- The **file-service** is the only component that touches object storage.
- The **message broker owner** declares the RabbitMQ queues.

The worker reads tasks, does the work and reports. It can be scaled freely: 3 replicas by default, 5 for the scalability test.

## 2. Assets generated

A 4-channel campaign has about 12 assets: **8 text** (this worker) and 4 media (media-worker). Per job, the worker
runs up to 8 text tasks and 1 packaging task.

| Channel | Text assets |
|---|---|
| LinkedIn | `POST`, `ARTICLE` |
| Instagram | `CAPTION`, `HASHTAGS` |
| TikTok | `VIDEO_SCRIPT`, `CAPTION` |
| Web | `BLOG_ARTICLE`, `META_DESCRIPTION` |

This is the list of tasks the campaign-manager publishes (agreed with its owner).

All generated text is in **English**, whatever the language of the brief.

## 3. Interfaces

### 3.1 Messages (RabbitMQ)

| Direction | Queue | Message |
|---|---|---|
| in | `campaign.generation` | `campaign.generation.requested`: one text asset to generate |
| in | `campaign.package` | `campaign.package.requested`: assemble the package of a job |
| out | `campaign.results` (fanout exchange, bound to the queue of the same name) | `campaign.task.started`, `campaign.task.succeeded`, `campaign.task.failed` |
| out | `campaign.retry` (exchange) | Copy of a task to retry later (see §5) |

The worker may not write to the default exchange: it publishes its results to the `campaign.results` exchange. The
fanout exchange ignores the routing key; the worker still sends `campaign.results`, so the logs stay readable.

Every message carries the same envelope:

```json
{
  "messageId": "msg_001",
  "messageType": "campaign.generation.requested",
  "schemaVersion": "1.1",
  "jobId": "job_789",
  "taskId": "task_789_linkedin_post",
  "campaignId": "cmp_123",
  "companyId": "company_001",
  "taskType": "TEXT_GENERATION",
  "run": 1,
  "attempt": 1,
  "correlationId": "c0a8-41f2-job_789",
  "input": {
    "channel": "LINKEDIN",
    "assetKind": "POST",
    "brandProfileVersion": "brand_v3",
    "guidelineVersion": "v2",
    "analysis": { "summary": "…", "keyMessages": ["…"] }
  }
}
```

- `run` is an integer that starts at 1 and is counted per task. It is copied unchanged into every result. When a user relaunches a task, the task keeps its `taskId`, `run` goes up by one and `attempt` goes back to 1.
- `attempt` goes from 1 to 4. The campaign-manager sets it to 1, and the worker increments it on each retry. The value in the body is the one that counts.
- `input.analysis` is the brief analysis produced by the analysis-worker (`output.summary`). The campaign-manager copies it into each task, frozen when the job is created. The worker ignores `briefFileId`.
- The brand profile and guideline versions are fixed when the job starts (BR5).

Every result carries the same envelope (`schemaVersion` `1.0`), plus `occurredAt` (ISO 8601, UTC).
`task.started` has nothing else. A successful result lists the produced files:

```json
{
  "messageId": "msg_3f9a1c…",
  "messageType": "campaign.task.succeeded",
  "schemaVersion": "1.0",
  "jobId": "job_789", "taskId": "task_789_linkedin_post", "campaignId": "cmp_123",
  "companyId": "company_001", "taskType": "TEXT_GENERATION",
  "run": 1, "attempt": 1, "correlationId": "c0a8-41f2-job_789",
  "occurredAt": "2026-11-06T10:15:30.123Z",
  "assets": [{ "fileId": "file_900", "kind": "POST", "contentType": "text/markdown", "sizeBytes": 1834 }],
  "error": null
}
```

A failed result has `assets: []` and `error: {code, message, retryable, retriesExhausted}`.

- `kind` is the task's `input.assetKind` (`POST`, `ARTICLE`…). For the packaging task it is `PACKAGE`, and the
  only asset is the ZIP: the manifest stays inside it.
- The campaign-manager ignores unknown fields. We may add an optional `generation` object (model, tokens) in
  schema `1.x`, but never prompts or brief content (SAD §4.5).

The JSON Schemas and examples live in `contracts/` (see `contracts/README.md`); they are meant to move to `docs/api/messages/` (SAD 3.7).

### 3.2 HTTP calls (internal network)

| Service | Call | Why |
|---|---|---|
| best-practices | `GET /internal/v1/guidelines/{channel}?version={v}` | Rules and format limits of the channel |
| auth-company | `GET /internal/v1/companies/{companyId}/profile?version={v}` | Brand profile (name, mission, vision…) |
| file-service | `POST /internal/v1/files?companyId=…&kind=asset\|package&campaignId=…&taskId=…&run=…&filename=…` (raw body) | Store an asset or a package |
| file-service | `GET /internal/v1/files/{fileId}/content?companyId=…` | Read assets when packaging |
| OpenAI | Chat Completions API (HTTPS) | Generate the text |

- best-practices and auth-company are called on internal routes: no user JWT, not routed by the gateway.
- **best-practices** answers `channel`, `version`, `active`, `rules` (list of strings) and `formatSpecifications`,
  keyed by asset kind (`POST`, `HASHTAGS`…). Each kind has optional integers `maxChars`, `minWords`, `maxWords`,
  `minHashtags`, `maxHashtags`; a missing field means no limit. An old version answers `200` with `"active": false`;
  an unknown version answers `404`.
- **auth-company** answers `companyId`, `version`, `current`, `name`, `logoFileId`, `colours[]`, `mission`,
  `vision`, `background` and `updatedAt`. An old version answers `200` with `"current": false`; an unknown version or
  company answers `404 RESOURCE_NOT_FOUND`. There is no `tone` and no `values`: the worker leaves them empty.
- **file-service** (contract: `file-service/docs/openapi.yaml`): the upload sends the raw body with `Content-Type`,
  `Content-Length` and `X-Content-SHA256`. It is idempotent on `(companyId, taskId, run, kind)`: `201` for a new file,
  `200` with the file stored first for a replay, `409` while the same key is being uploaded elsewhere (retried). The
  answer echoes `companyId`. A download answers `404` for a file of another company and carries `X-Company-Id`,
  `X-Campaign-Id` and `X-Task-Id`, which the worker compares with the task.

The clients (`internal/client`) never follow redirects, never use a proxy, never send `X-Forwarded-*` (the internal
routes answer `404` to them), send `X-Correlation-ID`, and cap every answer (JSON 1 MiB, asset 100 MiB, package
200 MiB). They check what they get back:

| Answer | Error code |
|---|---|
| `404` (unknown version, company or file) | `INPUT_NOT_FOUND` |
| Timeout, connection error, `408`, `429`, `5xx`, upload `409`, unusable answer | `DEPENDENCY_UNAVAILABLE` (retried) |
| `413`, or an answer over its limit | `INPUT_TOO_LARGE` |
| Profile, stored file or downloaded file of another company (or campaign, task) | `TENANT_MISMATCH` |
| Guideline of another channel or version | `GUIDELINE_VERSION_MISMATCH` |
| Brand profile of another version | `INPUT_NOT_FOUND` |
| Other `3xx` / `4xx` | `INTERNAL_ERROR` (not retried) |

Timeouts: connect 2 s, response 5 s, file streams 20 s, LLM 180 s.

## 4. Processing flow

### 4.1 Text generation

```mermaid
sequenceDiagram
    participant Q as RabbitMQ
    participant W as generation-worker
    participant S as best-practices / auth-company
    participant L as LLM
    participant F as file-service
    Q->>W: generation task
    W->>Q: task.started
    W->>S: guideline + brand profile (pinned versions)
    W->>L: prompt (JSON output)
    L-->>W: title, body, hashtags…
    W->>W: validate limits, render Markdown
    W->>F: store asset (key = taskId + run)
    W->>Q: task.succeeded
    W->>Q: ack
```

1. Validate the message. If it is invalid, the task fails at once and is not retried.
2. Publish `task.started`. The campaign-manager does this for every attempt.
3. Fetch the guideline and the brand profile, at the versions pinned in the task.
4. Build the prompt:
   - The **system** message holds the instructions: role, English only, guideline rules, output format.
   - The **user** message holds the brand profile and the analysis, inside delimiters. They are treated as data, never as instructions.
5. Call the LLM. It must return JSON: `title`, `body`, `hashtags`, `callToAction`, `sections` and `scenes`.
6. Check the guideline limits (length, number of hashtags…).
   - If a limit is broken, make **one** repair call.
   - If it is still wrong, the task fails.
7. Render the Markdown, store it through file-service, and publish `task.succeeded`. The asset carries a `generation`
   object (provider, model, prompt template version, tokens, LLM calls), never a prompt or text.

With OpenAI (Chat Completions, strict Structured Outputs, `store=false`, no SDK retries): a refusal or
`finish_reason=content_filter` is `AI_CONTENT_REFUSED`; `finish_reason=length` or an invalid JSON answer gets the
repair call; `429` is `AI_PROVIDER_RATE_LIMITED` except `insufficient_quota` (`AI_PROVIDER_REJECTED`); other `4xx`
are `AI_PROVIDER_REJECTED`; `408`, `409`, `5xx` and connection errors are `AI_PROVIDER_UNAVAILABLE`.

### 4.2 Packaging

1. Read the list of assets of the job from the task. It covers text and media, succeeded or failed.
2. Download each delivered file and write it into a ZIP. The ZIP is built in a temp file in `/tmp`, not in memory,
   and deleted at the end of the attempt.
3. Name each entry only from the channel, the asset kind and the content type (`linkedin/post.md`,
   `tiktok/video.mp4`). Allowed types: `text/markdown`, `image/png`, `image/jpeg`, `image/webp`, `video/mp4`.
   Text is deflated, media are stored as they are.
4. Add `manifest.json` (the last entry):
   - campaign (id, name), job, `generatedAt`, `brandProfileVersion`,
   - `status`: `SUCCEEDED`, `PARTIALLY_SUCCEEDED` or `FAILED` (informative; the campaign-manager decides the job status),
   - `delivered[]`: path, channel, asset kind, task, guideline version, content type, size,
   - `missing[]`: channel, asset kind, task, guideline version and the reason (`error {code, message}`, message cut
     at 500 characters).
5. Store the ZIP through file-service (`kind=package`, `application/zip`) and publish `task.succeeded` with the
   `PACKAGE` asset.

Special cases:
- If every asset failed, the ZIP still contains the manifest (BR10).
- A delivered asset is moved to `missing[]` and the package does not fail when its file is gone (`404`,
  `INPUT_NOT_FOUND`), carries another campaign or task label (`TENANT_MISMATCH`), is announced over 100 MiB
  (`INPUT_TOO_LARGE`), has a content type outside the list (`UNSUPPORTED_ASSET_KIND`) or is served with another
  content type than the task declares (`INVALID_MESSAGE`).
- Any other download problem fails the attempt (retried): file-service down, or bytes that do not match
  `X-Content-SHA256`.
- Job membership: file-service does not know jobs, so each file must carry the task's `campaignId` and its own asset
  `taskId` (ownership headers). An asset that names the package task itself, or two assets with the same `fileId`,
  make the task invalid.
- Limits: 50 assets, 100 MiB per asset, 200 MiB per ZIP.

## 5. Reliability

### 5.1 The rule: record → publish → acknowledge

For every task the order is always:
1. Write the outcome to the local task log.
2. Publish the result and wait for the broker's confirmation.
3. Acknowledge the message.

If the worker crashes at any point, RabbitMQ redelivers the task, and the task log prevents doing the work twice.

| Outcome | What the worker does |
|---|---|
| Success | publish `task.succeeded`, ack |
| Temporary error, attempt < 4 | republish a copy with `attempt + 1` to the retry exchange, ack |
| Permanent error, or attempt 4 | publish `task.failed`, reject → dead-letter queue |
| Worker stopping | the task gets a grace period (30 s) to finish; after it, nack with requeue: the task is redelivered to another replica, never reported as failed |

If the broker does not confirm a publish (nack, timeout, unroutable message, full retry queue), the worker tries
again with backoff for up to 30 s. If it still fails, the task goes back to its queue (`nack` with requeue) and is
never acknowledged without a confirmed outcome. Thanks to the task log, the redelivery publishes the recorded result
or retry copy again without running the task a second time.

If the RabbitMQ connection is lost, the worker stays up: it reports itself not ready and connects again with a
backoff (1 s to 30 s). A task in progress finishes; its result is published on the new connection, and the task
log replays it when RabbitMQ redelivers the unacknowledged message.

### 5.2 Retries

- Temporary errors (timeouts, HTTP 429, 5xx) are retried after **10 s, 60 s and 300 s**. That makes 4 attempts in total (BR7).
- The wait happens inside RabbitMQ, so the worker stays free for other tasks in the meantime.
- How it works (agreed with the broker owner):
  - The retry copy goes to a headers exchange `campaign.retry`, with the header `retry-delay` set to `10s`, `60s` or `300s`.
  - Each retry queue has a fixed TTL. When the TTL expires, the message goes back to its original queue.
  - The header must not start with `x-`, because RabbitMQ ignores such headers for routing.

### 5.3 Circuit breaker

- After **5 consecutive** LLM failures, the worker stops calling the provider for **30 s**, then lets one test call through.
  If it succeeds the breaker closes; if it fails the breaker opens again. Each replica has its own breaker.
- Only provider failures count towards opening it: timeouts, HTTP 429 and 5xx (`AI_PROVIDER_TIMEOUT`,
  `AI_PROVIDER_RATE_LIMITED`, `AI_PROVIDER_UNAVAILABLE`). Answers that show the provider works (a rejected request, a
  refusal, an output that breaks the format) and cancellations neither open nor close it.
- While the breaker is open, tasks are postponed: a copy with the **same attempt** goes to the 60 s retry queue. A
  postponement **does not use an attempt**. Each task run can be postponed at most 3 times (AMQP header `deferrals`,
  kept by the retry queues); after that, `CIRCUIT_OPEN` uses attempts like any temporary error.
- A postponed delivery has an outcome: it does not count towards the poison-message limit (3 deliveries of the same
  attempt without an outcome).

### 5.4 Idempotency

- A task can be delivered more than once: RabbitMQ delivers *at least* once.
- The worker keeps a **task log** in SQLite, keyed by `taskId` and `run`. The file is shared by the replicas through one Docker volume (SAD ADR-03).
- If a task is already finished, the stored result is published again and the LLM is not called.
- **(pending, file-service)**
  - Storing the same `(taskId, run, kind)` twice must return the same `fileId`.
  - A file must become visible only once it is fully uploaded.

### 5.5 Worst-case duration (R4)

| Case | Duration |
|---|---|
| Provider hanging | 4 × 180 s + 10 + 60 + 300 s + 3 postponements ≈ **22 min**, under the 30 min target |
| Provider answering errors | ≈ 9 min |

The LLM timeout stays at **180 s** (SAD Table 13). On top of it, each text attempt has an end-to-end **deadline of
10 min** (`GW_TEXT_TASK_DEADLINE`). It is a safety net, not an expected duration: the longest legitimate attempt is a
generation call and one repair call that each take up to 180 s, plus three internal HTTP calls (5 s each), so
375 s. The deadline only cuts an attempt that is stuck elsewhere. The R4 figures above do not change: when the
provider hangs, the call times out after 180 s and there is no repair call.

The campaign-manager's watchdog counts from the last `task.started`, attempt by attempt (the wait in the
queue before the first one has its own limit, `QUEUE_TIMEOUT_S`, 3 h). It must cover one attempt
plus the longest retry delay: 10 min + 5 min, so **16 min** for text tasks (agreed). In the demo, the deadline is
30 s and not 10 s, because internal HTTP timeouts are not scaled (§5.6). The demo watchdog is therefore set
directly, to 40 s, instead of being 16 min ÷ 60. On the campaign-manager side this is the variable
`TEXT_TASK_TIMEOUT_S`: 960 in real time, 40 in the demo `.env` (agreed).

### 5.6 Demo timings

The demo divides provider-related durations by 60 (`TIME_SCALE=60`). This applies to the retry delays, the LLM timeout and the breaker's open time.

| Not divided | Reason |
|---|---|
| HTTP timeouts | Internal calls are not slowed down in the demo |
| Heartbeats | Not provider-related |
| Simulator latency | Already given in demo seconds (1–3 s) |

The demo LLM timeout has a floor of 6 s, so that a normal 3 s call never times out.

## 6. Errors

`error.message` is a fixed, user-safe text per code. Details only go to the logs.

| Code | Retried | Meaning |
|---|---|---|
| `INVALID_MESSAGE` | no | Malformed or invalid task |
| `UNSUPPORTED_ASSET_KIND` | no | Channel/asset kind not in the catalogue |
| `INPUT_NOT_FOUND` | no | Guideline, profile or file not found |
| `INPUT_TOO_LARGE` | no | Size limit exceeded |
| `TENANT_MISMATCH` | no | A returned object belongs to another company |
| `AI_PROVIDER_REJECTED` | no | Invalid request, key or quota |
| `AI_CONTENT_REFUSED` | no | The model refused the content |
| `OUTPUT_CONSTRAINT_VIOLATION` | no | Output still breaks the guideline after one repair |
| `AI_PROVIDER_TIMEOUT` | yes | LLM did not answer in time |
| `AI_PROVIDER_RATE_LIMITED` | yes | HTTP 429 |
| `AI_PROVIDER_UNAVAILABLE` | yes | HTTP 5xx or connection error |
| `CIRCUIT_OPEN` | postponed | Breaker open (see §5.3) |
| `DEPENDENCY_UNAVAILABLE` | yes | An internal service is down or slow |
| `INTERNAL_ERROR` | yes | Unexpected error |

## 7. Security

- **Tenant isolation**:
  - `companyId` comes from the task.
  - Every object read back (profile, files) and every upload answer must carry the same `companyId`. Otherwise the task fails with `TENANT_MISMATCH`.
  - A package only contains files of its own job.
- **Safe ZIP**: entry names are built from known values only, so no path from a message can reach the archive. Sizes are limited.
- **Secrets**:
  - The OpenAI key and the RabbitMQ credentials come from environment variables.
  - They are never logged or committed. gitleaks runs in CI.
- **Logs** never contain prompts, generated text, brief content or personal data.
- **Data sent to OpenAI**:
  - Sent: brand profile text, guideline rules and the analysis fields.
  - Never sent: IDs, user data or the raw brief.
  - Requests are sent with `store=false`, to the fixed endpoint `https://api.openai.com/v1`.
- **Container**: non-root, no published port, internal networks only, plus outbound access for the LLM.
- **Accepted risk (MVP)**: internal calls are not authenticated. The internal Docker network and the tenant checks above mitigate it.

## 8. Observability

- **Logs**:
  - One JSON line per event.
  - Each line has `timestamp`, `service`, `replica`, `level`, `correlationId`, `companyId`, `jobId`, `taskId`, `attempt` and `event`.
  - The `correlationId` from the task is forwarded on every HTTP call and every published message.
- **Metrics** (`/metrics`, prefix `gw_`):
  - tasks processed by type, status and error code,
  - task duration, time waited in the queue,
  - retries, redeliveries, dead-lettered tasks,
  - LLM calls, latency and tokens,
  - circuit breaker state, RabbitMQ connection state.
- **Health**:
  - `GET /health/live` answers when the process runs. The Docker healthcheck uses it.
  - `GET /health/ready` answers when SQLite is writable, RabbitMQ is connected and the queues exist.

## 9. Technology

- **Language**: Go 1.27, built as a static binary on a distroless image.
  - This worker is in Go while the SAD lists Python libraries for section 4. Each service is free to choose its stack.

| Need | Library |
|---|---|
| RabbitMQ client | `amqp091-go` |
| OpenAI client | `openai-go` |
| Circuit breaker | `gobreaker` |
| Task log | SQLite (`modernc.org/sqlite`) |
| Logs | `log/slog` |
| Metrics | Prometheus client |

- **LLM**:
  - In production, OpenAI.
  - In tests and experiments, an in-process simulator. Its latency and error rate can be changed while it runs (needed for the provider-outage experiment E4).

## 10. Deviations from the SAD

| SAD | This design | Why |
|---|---|---|
| Task schema 1.0 | 1.1: adds `run` and `input.analysis` | Team decisions on relaunches and on how the analysis is passed |
| No package task schema | Defined (assets with status, file, type, size) | Needed to build the ZIP and the manifest |
| Python libraries (§4) | Go equivalents | Language choice for this worker |
| Breaker sends tasks "straight to retry" | Postponement does not use an attempt | Avoids failing tasks after a short outage |
| Watchdog 5 min for text | 16 min, counted per attempt (agreed); 40 s in the demo | Must cover one attempt (deadline 10 min) plus the longest retry delay |
| Every service validates the JWT | No auth on internal worker calls (MVP) | Accepted risk, see §7 |
