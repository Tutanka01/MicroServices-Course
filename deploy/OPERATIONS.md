# Operations guide

How to watch the platform, react to an incident, and save its data. Every command runs from the
repository root, on the stack started with [README.md](README.md). For a new version, see
[UPDATE_ROLLBACK.md](UPDATE_ROLLBACK.md).

## Is it healthy?

```sh
docker compose ps                       # every service "healthy"; minio-init "exited (0)" is normal
curl -s -o /dev/null -w '%{http_code}\n' --cacert api-gateway/certs/tls.crt https://localhost/api/v1/campaigns
                                        # 401: gateway and campaign-manager answer
docker compose exec rabbitmq rabbitmqctl -q list_queues name messages consumers
sh scripts/e2e.sh                       # one full campaign, from registration to the ZIP
```

`docker compose ps` hides stopped containers: add `-a` to see them. Dashboards are in Grafana, see
[Monitoring](README.md#monitoring). What to look at:

| Panel | Normal | Otherwise |
|---|---|---|
| Services (replicas up) | 2 for campaign-manager and file-service, at least 1 elsewhere | read the logs of the missing one |
| Gateway 5xx per second | 0 | a service is down, or the disk is full |
| Messages waiting per queue | goes back to 0 after a burst | add workers |
| LLM circuit breaker | closed | the AI provider is failing |

There is no alert: somebody has to look.

## Logs

Services write one JSON object per line on their standard output. No secret or token is logged.

```sh
docker compose logs -f --tail 100 campaign-manager
docker compose logs --no-color | grep '<correlation id>'      # one request or job, in every service
```

Each API answer carries its id in the `X-Correlation-ID` header, and in the body of an error.

## Automatic recovery

| Event | What happens |
|---|---|
| A process stops or crashes | Docker restarts it (`restart: unless-stopped`) |
| A process hangs | its healthcheck fails and `autoheal` restarts it, if the service has the `autoheal` label; the gateway, RabbitMQ, MinIO, generation-worker and llm-api do not: `docker compose restart <service>` |
| A worker dies during a task | RabbitMQ gives the task to a worker again |
| A task fails for a temporary reason | retried after 10 s, 60 s and 300 s, then reported as failed; the user can retry the failed assets |
| The AI provider is down | the circuit breaker stops calling it, then tests it again |

`docker stop` and `docker kill` count as a manual stop: Docker does not restart the container. Use
`docker compose up -d` to bring it back.

## Scaling

```sh
docker compose up -d --no-recreate --scale generation-worker=3 --scale analysis-worker=2 --scale media-worker=2
```

Later `docker compose up -d` commands go back to the default number: repeat the `--scale` options.
Keep one `best-practices` (its poller must run once) and one gateway, RabbitMQ and MinIO.

## Incidents

| Symptom | Likely cause | What to do |
|---|---|---|
| A service restarts in a loop | wrong or missing setting, missing key | read its logs, run `sh scripts/dev-setup.sh`, then `docker compose up -d` |
| 401 on every request after a login | the services do not have the same key pair | recreate them, see [JWT keys](#change-a-secret) |
| 503 on an upload or a generation | RabbitMQ or MinIO is down, or a queue is full | `docker compose ps`, then the queue list; the client can try again after `Retry-After` |
| 500 or 502 on many large uploads at once | `/tmp` of campaign-manager (512 MB per replica, about 25 briefs of 20 MB) is full | send fewer at a time, or raise the `tmpfs` size in `CampaignManager/deploy/compose.campaign-manager.yml` |
| Assets end as failed (`TASK_TIMEOUT`) while a queue is very long | they waited more than `QUEUE_TIMEOUT_S` (3 h) | add workers, or raise it in `CampaignManager/.env.campaign-manager` and run `docker compose up -d` |
| A job is `PARTIALLY_SUCCEEDED` | some assets failed | retry the failed assets in the web app once the cause is gone |
| Messages in `campaign.dead-letter` | tasks that failed for good | nothing is lost for the user, who sees the failure; look for the task id in the worker logs |
| The browser refuses the certificate | it expired (30 days) | `sh scripts/dev-setup.sh`, then `docker compose restart gateway` |
| File problems | | [table of the file service](../file-service/README.md#when-something-goes-wrong) |

## Backup and restore

The data is in Docker volumes: `auth_db`, `bp_db`, `campaign_db`, `file_db`, `generation-worker-data`
(SQLite) and `minio_data` (files). Save them together, with the services stopped: `campaign_db` refers to
files listed in `file_db` and stored in `minio_data`.

```sh
backup=$HOME/brightfield-backup/$(date +%Y%m%d-%H%M)
mkdir -p "$backup" && chmod 700 "$backup"
docker compose stop
for v in auth_db bp_db campaign_db file_db generation-worker-data minio_data; do
  docker run --rm -v "brightfield_$v:/data:ro" -v "$backup:/backup" alpine:3 tar czf "/backup/$v.tgz" -C /data .
done
cp .env "$backup/env"
docker compose up -d
```

`.env` holds `MINIO_KMS_SECRET_KEY`: without this key the saved files cannot be decrypted. The backup is
therefore as secret as the platform: keep it out of Git and of shared folders.

To restore, set `backup` to the folder to use. **This replaces the current data**, so back it up first:

```sh
docker compose stop
for v in auth_db bp_db campaign_db file_db generation-worker-data minio_data; do
  docker run --rm -v "brightfield_$v:/data" -v "$backup:/backup:ro" alpine:3 \
    sh -c "tar tzf /backup/$v.tgz >/dev/null && find /data -mindepth 1 -delete && tar xzf /backup/$v.tgz -C /data"
done
docker compose up -d
```

On another machine, first copy `env` to `.env`, then run `sh scripts/dev-setup.sh` and `docker compose create`.
Messages still in RabbitMQ are not saved: the jobs they belong to end as failed or partial, and can be retried.

## Change a secret

| Secret | How |
|---|---|
| Password of a broker user | delete its `BROKER_PASSWORD_...` line in `.env`, run `sh scripts/dev-setup.sh`, then `docker compose up -d --force-recreate rabbitmq` and `docker compose up -d` |
| JWT keys | delete the two files of `auth-service/keys/`, run `sh scripts/dev-setup.sh`, then `docker compose up -d --force-recreate auth-company best-practices campaign-manager file-service`; every user logs in again |
| `MINIO_KMS_SECRET_KEY` | never change it on a stack that holds files: they could not be read any more |
