# Media Generation Worker: integration contract

## Scope
- One IMAGE (PNG) asset per task, for the channels LINKEDIN, INSTAGRAM, TIKTOK and WEB.
- No video: a non-IMAGE task is rejected.
- Simulated provider only.

## RabbitMQ
The message broker owns the topology and the permissions; the worker declares nothing.

| Direction | Destination | Content |
|---|---|---|
| consumes | queue `campaign.media` | `campaign.media.task`, manual ACK, prefetch 1 |
| publishes | fanout exchange `campaign.results` (empty routing key) | `campaign.task.started`, `campaign.task.succeeded`, `campaign.task.failed` |
| publishes | headers exchange `campaign.retry` | the same task with `attempt + 1` and the header `retry-delay` |

Publishes are mandatory and confirmed. The delivery is ACKed only after the result or the retry is confirmed. A malformed message is rejected without requeue, so the queue dead-letters it.

## Worker lifecycle
1. Validate the envelope, `run`, channel, IMAGE kind, PNG format and prompt.
2. Publish `campaign.task.started`.
3. Generate the PNG and upload it to the File Service.
4. Publish `campaign.task.succeeded` with `assets[0]`: `fileId`, `kind`, `contentType`, `sizeBytes`.

The `messageId` of an event is derived from `taskId`, `run`, `attempt` and the event type, so a redelivery produces the same id.

## Failures and retries
- Four attempts in total; the delays before attempts 2, 3 and 4 are 10 s, 60 s and 300 s.
- Retried: timeouts, File Service network errors and 408, 409, 429, 5xx answers, and a `started` or `succeeded` event that RabbitMQ did not accept.
- An intermediate failure publishes no `failed` event.
- A terminal failure publishes `campaign.task.failed` with `error.code` (`PROVIDER_TIMEOUT` or `MEDIA_TASK_FAILED`), a fixed user-safe `error.message`, `retryable` and `retriesExhausted`. Details are in the worker logs only.
- If the retry or the `failed` event cannot be published, the original delivery is requeued.

## File Service
- `POST /internal/v1/files`, raw bytes body (not multipart).
- Query parameters: `companyId`, `kind=asset`, `campaignId`, `taskId`, `run`.
- Headers: `Content-Type: image/png`, `Content-Length`, `X-Content-SHA256`; max 100 MiB.
- 201 is a new file; 200 returns the existing file of the same `(companyId, taskId, run, kind)`, so a retry creates no duplicate.
- The answer gives `fileId`, `contentType` and `sizeBytes`.
- No authentication on the internal network (`FILE_SERVICE_TOKEN` stays empty).

## Timing
`IMAGE_TASK_TIMEOUT_S` (600 s by default) covers one attempt, generation and upload included; retry delays are not part of it. It is checked after each step, it does not interrupt a running one.
