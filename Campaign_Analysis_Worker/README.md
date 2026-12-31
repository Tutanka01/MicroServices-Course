# Campaign Analysis Worker

Turns an uploaded campaign brief into the structured summary used to generate the campaign.

## Flow

1. Consumes `campaign.analysis` (one message at a time) and publishes `campaign.task.started`.
2. Reads the brief from the File Service (`GET /internal/v1/files/{id}/content`, read-only).
3. Extracts its text and sends it to the LLM (`POST /api/v1/analyze`) behind a circuit breaker.
4. Publishes `campaign.task.succeeded` (`output.summary`, see `contracts/`) on `campaign.results`.

A temporary failure goes to `campaign.retry` (10 s, 60 s, 300 s). A permanent failure, or the
fourth attempt, publishes `campaign.task.failed` and dead-letters the message. A message that is
not a JSON object is dead-lettered without an event.

## Briefs

| Format | Text read |
|--------|-----------|
| PDF | text layer of the first 500 pages (no OCR); AES-encrypted files are refused |
| DOCX | document body, tables and text boxes included; not headers, footers or notes |
| PPTX | slides in order; not speaker notes |
| TXT, MD | UTF-8, UTF-16 with BOM, otherwise Windows-1252 |

The File Service limits uploads to 20 MB. The text sent to the LLM is cut at 200,000 characters.
A DOCX/PPTX may hold at most 20 MB of uncompressed XML, and XML with a DTD is refused.

## Error codes

| Code | Retried | Cause |
|------|---------|-------|
| `INPUT_UNREADABLE` | no | unsupported type, damaged, password-protected, too large, or no text |
| `INPUT_NOT_FOUND` | no | the File Service does not have the brief |
| `TENANT_MISMATCH` | no | the File Service refused the company |
| `INVALID_MESSAGE` | no | `companyId` or `input.briefFileId` is missing |
| `AI_PROVIDER_TIMEOUT` | yes | the LLM or File Service timed out |
| `AI_PROVIDER_RATE_LIMITED` | yes | HTTP 429 |
| `CIRCUIT_OPEN` | yes | 5 consecutive LLM failures; 30 s pause |
| `DEPENDENCY_UNAVAILABLE` | yes | HTTP 5xx or unreachable service |
| `INTERNAL_ERROR` | depends | unexpected error (retried) or other HTTP 4xx (not retried) |

## Environment variables

| Name | Default |
|------|---------|
| `RABBITMQ_URL` | required |
| `FILE_SERVICE_URL` | `http://file-service:8080` |
| `FILE_SERVICE_TIMEOUT_SECONDS` | `30` |
| `LLM_SERVICE_URL` | `http://llm-api:8080` |
| `LLM_ANALYSIS_ENDPOINT` | `/api/v1/analyze` |
| `LLM_TIMEOUT_SECONDS` | `180` |
| `HEARTBEAT_FILE` | `/tmp/heartbeat` |

The container runs as a normal user and only writes the heartbeat file, so its root filesystem
can be read-only with a `/tmp` tmpfs. It is unhealthy when that file is older than 30 s.

## Tests

```sh
pip install -r requirements-dev.txt
python -m pytest -q
```
