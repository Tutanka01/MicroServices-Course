# Message contracts — generation worker

JSON Schemas (draft 2020-12) of the RabbitMQ messages the generation worker consumes and publishes, with one
example each. Each schema is self-contained: no `$ref` to another file. Design and rules: `../docs/design.md` §3.1.

| Message | Queue | Producer → consumer | Schema | Example |
|---|---|---|---|---|
| `campaign.generation.requested` (schema 1.1) | `campaign.generation` | campaign manager → generation worker | [schema](campaign.generation.requested.schema.json) | [example](examples/campaign.generation.requested.json) |
| `campaign.package.requested` (schema 1.0) | `campaign.package` | campaign manager → generation worker | [schema](campaign.package.requested.schema.json) | [example](examples/campaign.package.requested.json) |
| `campaign.task.started` (schema 1.0) | `campaign.results` | generation worker → campaign manager | [schema](campaign.task.started.schema.json) | [example](examples/campaign.task.started.json) |
| `campaign.task.succeeded` (schema 1.0) | `campaign.results` | generation worker → campaign manager | [schema](campaign.task.succeeded.schema.json) | [text](examples/campaign.task.succeeded.json), [package](examples/campaign.task.succeeded.package.json) |
| `campaign.task.failed` (schema 1.0) | `campaign.results` | generation worker → campaign manager | [schema](campaign.task.failed.schema.json) | [example](examples/campaign.task.failed.json) |

The worker publishes the results to the fanout exchange `campaign.results`, bound to the queue of the same name. It
does not use the default exchange.

## Rules for consumers

- **Unknown fields are ignored** (`additionalProperties: true`). A 1.x version may add optional fields. The first one:
  each text asset of a `task.succeeded` carries an optional `generation` object (provider, model, prompt template
  version, tokens, LLM calls); it never holds prompts, brief content or generated text.
- `schemaVersion` matches `^1\.[0-9]+$`: any 1.x is accepted.
- `run` is echoed unchanged in every result; drop results whose `run` is older than the current one.
- `task.started` is published at **each attempt**. The text watchdog counts from the last one (960 s real, 40 s demo);
  the time before the first one is not counted.
- Result `messageId`s are deterministic: a result published again after a crash has the same `messageId` and the same
  `occurredAt`. Deduplicate on `messageId`.
- `error.message` is a constant, user-safe text per `error.code`; technical details stay in the worker's logs.

## Keeping them in sync

The result examples are generated from the worker's own code, and every example is validated against its schema
(`internal/domain/contracts_test.go`). After a change to the result messages:

```sh
go test ./internal/domain -update   # rewrite the result examples
make test                           # check examples and worker output against the schemas
```

These files are meant to move to the repository-level `docs/api/messages/` (SAD §3.7).
