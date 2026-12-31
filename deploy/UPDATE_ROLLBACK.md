# Update and rollback guide

How to install a new version on a running stack, and go back if it is wrong. Every command runs from the
repository root. `v1.0` is the version that runs and `v1.1` the new one: replace them with yours.

## Before

1. Read what changes between the two versions: `git log --oneline v1.0..v1.1`.
2. Check the databases and the messages, see [What can go back](#what-can-go-back).
3. [Back up the data](OPERATIONS.md#backup-and-restore).
4. Keep the images that run now, to go back without a build:

   ```sh
   for s in api-gateway auth-company best-practices campaign-manager file-service generation-worker analysis-worker media-worker web-frontend; do
     docker tag brightfield/$s:dev brightfield/$s:v1.0
   done
   ```

## The whole platform

Simple, with a few seconds of interruption while the containers are replaced. Tasks wait in RabbitMQ.

```sh
git checkout v1.1
sh scripts/dev-setup.sh                 # adds the settings that are new in this version
docker compose build                    # the running version keeps answering
docker compose up -d
docker compose ps                       # every service healthy
sh scripts/e2e.sh                       # one full campaign must succeed
```

**Rollback:**

```sh
git checkout v1.0
for s in api-gateway auth-company best-practices campaign-manager file-service generation-worker analysis-worker media-worker web-frontend; do
  docker tag brightfield/$s:v1.0 brightfield/$s:dev
done
docker compose up -d --no-build
sh scripts/e2e.sh
```

## campaign-manager, one replica at a time

It has two replicas, so one can answer while the other is replaced.

1. Build the new image: `docker build -t brightfield/campaign-manager:v1.1 CampaignManager`
2. Choose it in `.env` (add the line if it is missing): `CM_IMAGE=brightfield/campaign-manager:v1.1`
3. Replace the replicas. The loop stops at the first new replica that is not healthy, before it removes an
   old one. It sleeps because the gateway looks for healthy replicas every 5 s:

   ```sh
   for old in $(docker compose ps -q campaign-manager); do
     docker compose up -d --wait --no-deps --no-recreate --scale campaign-manager=3 campaign-manager || break
     sleep 6
     docker stop "$old" && docker rm "$old"
   done
   docker compose ps campaign-manager   # two healthy replicas, with the new image
   ```

**Rollback:** the same three steps with the old image: `CM_IMAGE=brightfield/campaign-manager:v1.0` (tagged above,
no build), then the same loop. If the loop stopped by itself, the old replicas still answer: put the old
image back in `.env` and remove only the new container that is not healthy (`docker rm -f <its name>`).

`CM_IMAGE` stays in `.env`, so the next `docker compose up -d` keeps this version. Remove the line before an
update or a rollback of the whole platform, which uses the `:dev` images.

`file-service` works the same way, with `FS_IMAGE` and its name in the loop. The services with one replica
are replaced with `docker compose up -d --no-deps <service>` and stop answering for a few seconds.

**What to expect:** experiment E8 (`tests/experiments/run.py e8`) did this three times in each direction on
campaign-manager. A step took 24 s, all 24 jobs succeeded and none of the 1845 API calls failed. Two took 4 s:
the gateway first waits 2 s for a replica that is gone, then tries another one.

## What can go back

| Data | On update | On rollback |
|---|---|---|
| `auth_db` | missing profile columns are added at startup | the old version ignores them |
| `file_db` | numbered migrations run at startup | **the old version refuses to start on a newer schema**: restore the backup |
| `campaign_db`, `bp_db`, `generation-worker-data` | missing tables are created, existing ones are never changed | works as long as no table changed |
| Queues | RabbitMQ keeps a queue that exists with its old arguments | same |
| Messages | any `schemaVersion` 1.x is accepted and unknown fields are ignored | works while the change only adds optional fields |

A version that changes a table of `campaign_db`, `bp_db` or `generation-worker-data`, or the arguments of a queue,
cannot be installed with this guide alone: it needs its own migration.

## When to go back

Go back when a service does not become healthy, when `scripts/e2e.sh` fails, or when the 5xx rate in Grafana
does not return to 0 after the update. Restore the backup only if the data itself is wrong or the old version
refuses it: everything done since the backup is lost.
