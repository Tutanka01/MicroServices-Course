# RabbitMQ definitions (dev)

The topology (queues, exchanges, users, permissions) is owned by the message broker owner, in the shared files
`message-broker/definitions.json` (real retry delays: 10 s, 60 s, 300 s) and `message-broker/definitions.demo.json`
(delays divided by 60, for `GW_TIME_SCALE=60`).

`docker-compose.dev.yml` loads a **local copy** of one of them from this folder. The copies are git-ignored: they
hold the users' password hashes, which must not be duplicated in this folder. Get them from the branch that
holds the shared files. The worker needs the fanout exchange `campaign.results` (bound to the queue of the same
name): it publishes its results there, not to the default exchange. Until the broker fix is merged into `main`,
take the files from `fix/broker-results-exchange`:

```sh
git fetch origin
git show origin/fix/broker-results-exchange:message-broker/definitions.demo.json > deploy/rabbitmq/definitions.demo.json
git show origin/fix/broker-results-exchange:message-broker/definitions.json > deploy/rabbitmq/definitions.json
```

With older files, the topology check fails (`exchange campaign.results: ... NOT_FOUND`) and `/health/ready` stays
`503`.

The demo file is loaded by default; set `GW_RABBITMQ_DEFINITIONS=definitions.json` for the real delays.
Once the shared files are merged into this branch, the compose file should mount `../message-broker/` directly.
