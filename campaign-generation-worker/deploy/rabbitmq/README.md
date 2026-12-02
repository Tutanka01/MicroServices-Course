# RabbitMQ definitions (dev)

The topology (queues, exchanges, users, permissions) is owned by the message broker owner, in the shared files
`message-broker/definitions.json` (real retry delays: 10 s, 60 s, 300 s) and `message-broker/definitions.demo.json`
(delays divided by 60, for `GW_TIME_SCALE=60`).

`docker-compose.dev.yml` loads a **local copy** of one of them from this folder. The copies are git-ignored: they
hold the users' password hashes, which must not be duplicated in this folder. Get them from the branch that
holds the shared files (today `campaign_analysis_worker`):

```sh
git fetch origin
git show origin/campaign_analysis_worker:message-broker/definitions.demo.json > deploy/rabbitmq/definitions.demo.json
git show origin/campaign_analysis_worker:message-broker/definitions.json > deploy/rabbitmq/definitions.json
```

The demo file is loaded by default; set `GW_RABBITMQ_DEFINITIONS=definitions.json` for the real delays.
Once the shared files are merged into this branch, the compose file should mount `../message-broker/` directly.
