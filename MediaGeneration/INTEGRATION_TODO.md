# Items to confirm before end-to-end integration

1. **File Service OpenAPI:** confirm whether `taskId` and `run` are query parameters, headers, or JSON metadata. This starter currently sends both query parameters and `X-Task-Id` / `X-Task-Run` headers so the exact contract must replace the placeholders; do not keep unsupported extras.
2. **File Service authentication:** confirm whether a service JWT, mTLS, or another mechanism is required. `FILE_SERVICE_TOKEN` is a placeholder.
3. **File Service response:** confirm exact field names and types for the file identifier, `contentType`, and `sizeBytes`.
4. **RabbitMQ topology:** Alfredo must declare `campaign.results`, bind it to the Campaign Manager results queue, and grant the worker publish permission. Confirm exchange type and routing key.
5. **Retry/DLQ:** replace the development `basic_nack(requeue=True)` fallback with the agreed delayed retry queues (10s/60s/300s) and DLQ/permanent-error behavior. Avoid an infinite requeue loop.
6. **Message contract:** confirm `run`, media task input fields, result `outputRef` semantics, and whether result `messageId` should be new or preserve a task/correlation identity.
7. **Provider:** implement the actual external provider adapter. The included simulator creates PNG images only; it does not generate video.
8. **Video duration:** Mohamed's message specifies a 100 MiB size ceiling but does not state a duration ceiling. Ask for the authoritative rule.
9. **Result publication guarantee:** verify publisher confirms and broker durability settings match the project's at-least-once delivery requirement.
