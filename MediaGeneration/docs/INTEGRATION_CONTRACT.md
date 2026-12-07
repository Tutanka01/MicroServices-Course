# Media Generation Worker — integration contract (implementation draft)

## Confirmed scope from Lalo
- One IMAGE (PNG) asset per channel: LINKEDIN, INSTAGRAM, TIKTOK, WEB.
- VIDEO is out of current scope. The worker rejects non-IMAGE tasks.
- A job has 8 text + 4 image assets (the text assets are owned by other components).
- Watchdog is per attempt: starts on `campaign.task.started`; ends on `campaign.task.succeeded` or `campaign.task.failed`. `IMAGE_TASK_TIMEOUT_S` is independent of `TIME_SCALE`.
- Frontend must call the gateway with same-origin relative `/api/v1/...` URLs; gateway keeps that prefix.

## Worker lifecycle
1. Consume JSON from `campaign.media` with manual ACK.
2. Validate common envelope, run, channel, IMAGE kind and PNG format.
3. Publish `campaign.task.started` to `campaign.results` and begin the per-attempt timer immediately after the publish is confirmed.
4. Generate PNG, upload it to File Service, then publish `campaign.task.succeeded` with `output.fileId`, `output.contentType`, and `output.sizeBytes`.
5. On failure publish `campaign.task.failed`; when retryable and attempts remain, republish an incremented attempt to the configured retry queue.
6. ACK the original delivery only after the event/retry publish is confirmed. Malformed messages are rejected without requeue and rely on Alfredo's DLQ binding.

**Event naming note:** this package uses `campaign.task.started`, `campaign.task.succeeded`, and `campaign.task.failed` based on Lalo's wording. Campaign Manager/Alfredo must confirm exact messageType strings, routing key, and whether lifecycle events share `campaign.results`.

## File Service (Mohamed)
- POST `/internal/v1/files`, raw bytes body (not multipart).
- Sends `Content-Type`, `Content-Length`, `X-Content-SHA256`; max 100 MiB.
- Accepts 200 (idempotent existing `(taskId, run)`) and 201 (new file).
- Copies `fileId`, `contentType`, `sizeBytes` into success output.
- PNG only is sent by this worker.
- **Not confirmed in Mohamed's message:** whether `taskId` and `run` are query parameters, headers, or body metadata; response's exact `fileId` field; internal auth. Current code uses configurable query params and optional bearer token as provisional choices. Confirm before integration.

## Timing — what can and cannot be stated
- The watchdog setting defaults to 600 seconds per IMAGE attempt, matching the value Lalo proposed. This is a ceiling, not a measured real provider duration.
- Demo provider is local deterministic Pillow PNG rendering. It has no network provider timeout and is not an AI image-generation provider. Demo timeout settings are configured as 5 seconds for provider and 10 seconds for File Service, but actual maximum wall-clock duration must be measured in the integrated environment.
- Production provider is not selected/implemented. `IMAGE_PROVIDER_TIMEOUT_S=120` is a configurable placeholder budget, not a verified provider SLA. With a 30-second File Service request timeout, configured blocking-operation budgets sum to 150 seconds, excluding overhead. Do not report this as a proven maximum until a real adapter enforces its timeout and tests are run.
- Retry delays (10/60/300 seconds) occur between attempts, not inside one attempt's watchdog window. They are not added to `IMAGE_TASK_TIMEOUT_S`.

## RabbitMQ dependencies (Alfredo)
Alfredo must provision `campaign.media`, `campaign.results`, retry queues and bindings, DLQ policy, credentials and permissions. Worker intentionally does not declare topology. Confirm routing key and queue TTL/DLX behavior.

## Gateway / frontend (Lalo)
This archive contains the worker only. Frontend API calls must use relative same-origin `/api/v1/...` paths. Package download endpoint proposed by Campaign Manager: `GET /api/v1/campaigns/{id}/package` with optional `?jobId=...`; request the expiring link on click. Browser must never call internal File Service routes.

## Known limits before production
- No real AI provider adapter yet; simulated provider only.
- No video generation or duration validation (VIDEO explicitly out of current scope).
- No real RabbitMQ/File Service end-to-end integration tested here.
- Idempotency at File Service is relied on for repeated `(taskId, run)` uploads; worker-level persistent deduplication is not included.
- Exact task/result schema, lifecycle event types and routing must be approved by Campaign Manager/Alfredo.
