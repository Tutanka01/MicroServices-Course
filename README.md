# Brightfield Content Studio

A marketing team gives a campaign brief; the platform analyses it, writes the texts and draws the
images of each channel (LinkedIn, Instagram, TikTok, Web) following the brand profile and the
best practices of the channel, then delivers everything as one ZIP. Microservices course project,
by:

- Mohamad El Akhal El Bouzidi
- Ana Fernanda Salinas Escalera
- Eduardo Rios Gomez
- Jose Alfredo Vazquez Rosiles
- Laila Benassim

## Architecture

```mermaid
flowchart LR
    user([Browser]) -->|HTTPS| gw[API gateway<br/>Traefik]
    gw --> web[Web frontend<br/>React]
    gw --> auth[Auth & company<br/>FastAPI]
    gw --> bp[Best practices<br/>FastAPI]
    gw --> cm[Campaign manager<br/>FastAPI, 2 replicas]
    gw --> fs[File service<br/>Go, 2 replicas]
    fs --> minio[(MinIO)]
    cm <-->|tasks, results| mq{{RabbitMQ}}
    mq <--> aw[Analysis worker<br/>Python]
    mq <--> gen[Generation worker<br/>Go]
    mq <--> mw[Media worker<br/>Python]
    aw --> llm[LLM API<br/>simulated]
```

1. The user signs up, completes the brand profile, creates a campaign and uploads a brief (PDF,
   DOCX, PPTX, TXT or MD). The campaign manager stores it in the file service and queues its analysis.
2. The **analysis worker** extracts the text of the brief and summarises it.
3. The user starts a generation job: one task per asset. The **generation worker** writes the texts,
   the **media worker** draws one image per channel. Both store their files in the file service.
4. When every asset is finished, the generation worker builds the ZIP and its manifest. A failed
   asset does not block the others, and can be retried.

The campaign manager alone owns the state of the jobs; workers only read tasks and publish
results. A task that fails for a temporary reason is retried after 10 s, 60 s and 300 s, then reported as failed.
Each service has its own database, and only the file service reaches the object storage.

| Folder | Service |
|---|---|
| [`api-gateway/`](api-gateway/README.md) | Single entry point: HTTPS, rate limits, correlation IDs |
| [`auth-service/`](auth-service/README.md) | Accounts, JWT, companies and brand profiles |
| [`best-practices/`](best-practices/README.md) | Versioned guidelines of each channel, poller of public sources |
| [`CampaignManager/`](CampaignManager/README.md) | Campaigns, briefs, generation jobs, packages |
| [`Campaign_Analysis_Worker/`](Campaign_Analysis_Worker/README.md) | Brief text extraction and analysis |
| [`campaign-generation-worker/`](campaign-generation-worker/README.md) | Texts and ZIP packages |
| [`MediaGeneration/`](MediaGeneration/README.md) | Images |
| [`file-service/`](file-service/README.md) | Upload, download and expiry of every file |
| [`WebFrontEnd/`](WebFrontEnd/README.md) | Web app |
| [`message-broker/`](message-broker/readme) | RabbitMQ queues, users and permissions |
| [`deploy/`](deploy/README.md) | Running everything together, monitoring |
| `scripts/` | Setup of a machine, end-to-end check |
| [`tests/experiments/`](tests/experiments/README.md) | Scripts, test data and results of the validation experiments |
| `.github/workflows/` | Continuous integration: one workflow per service, and the whole platform |

| Guide or contract | Where |
|---|---|
| Deployment | [`deploy/README.md`](deploy/README.md) |
| Operations | [`deploy/OPERATIONS.md`](deploy/OPERATIONS.md) |
| Update and rollback | [`deploy/UPDATE_ROLLBACK.md`](deploy/UPDATE_ROLLBACK.md) |
| REST APIs (OpenAPI) | [auth and company](auth-service/docs/openapi.json), [best practices](best-practices/docs/openapi.json), [campaign manager](CampaignManager/docs/openapi.yaml), [file service](file-service/docs/openapi.yaml) |
| Access token | [`auth-service/JWT_CONTRACT.md`](auth-service/JWT_CONTRACT.md) |
| Messages (JSON Schema) | [analysis](Campaign_Analysis_Worker/contracts/), [texts and packages](campaign-generation-worker/contracts/README.md), [images](MediaGeneration/docs/INTEGRATION_CONTRACT.md), [queues](message-broker/readme) |

**The AI is simulated by default**, so the platform runs offline, for free, with repeatable
results: the analysis comes from `deploy/llm-api/`, texts from templates and images from a local
drawing. Texts can use OpenAI: set `GW_LLM_PROVIDER=openai`, `OPENAI_API_KEY` and
`GW_OPENAI_MODEL` in `campaign-generation-worker/.env.generation-worker`.

## Running the platform

The whole platform runs on one machine with Docker Compose, behind one gateway. A setup script
first writes the local files that `docker-compose.yml` needs, all git-ignored: the root `.env`
(random File Service secrets and broker passwords), the broker definitions with these
passwords, the JWT key pair of the auth service and the env files of the services. It never
overwrites a file that exists (it only adds settings missing from an older `.env` and replaces
a stale API URL in `WebFrontEnd/.env`), so it can run again at any time. Details:
[deploy/README.md](deploy/README.md).

### macOS and Linux

Needs Docker (Compose v2), `openssl` and `jq`.

```sh
sh scripts/dev-setup.sh
docker compose up -d --build
docker compose ps              # every service healthy after ~30 s
```

### Windows

Needs [Docker Desktop](https://docs.docker.com/desktop/setup/install/windows-install/) with the
WSL 2 backend (Linux containers, the default) and [Git for Windows](https://git-scm.com/download/win).
Nothing else: the Windows setup script uses only the PowerShell built into Windows 10 and 11 (no
`openssl`, no `jq`).

1. Clone the repository. The `.gitattributes` file keeps LF line endings for every text file,
   whatever `core.autocrlf` says, since the containers read some of them (see
   [Troubleshooting](#troubleshooting-on-windows) for a clone made before it existed).

   ```powershell
   git clone https://github.com/Tutanka01/MicroServices-Course.git
   cd MicroServices-Course
   ```

2. Start Docker Desktop and wait until it says *Engine running*.

3. Run the setup script, from PowerShell or `cmd`, at the root of the repository:

   ```powershell
   scripts\dev-setup.cmd
   ```

   `dev-setup.cmd` runs `scripts\dev-setup.ps1` with PowerShell 7 if it is installed, else
   with Windows PowerShell 5.1, without changing the execution policy of the machine. To call
   the PowerShell script yourself:

   ```powershell
   powershell -NoProfile -ExecutionPolicy Bypass -File scripts\dev-setup.ps1
   ```

   It writes the same files as `scripts/dev-setup.sh`, in the same formats (UTF-8 without BOM,
   LF line endings), and prints only file names, never a secret. If Python is installed,
   `python scripts\check-dev-setup.py` checks them (CI does it on a Windows runner, with both
   PowerShells: `.github/workflows/dev-setup-windows.yml`).

4. Build and start everything:

   ```powershell
   docker compose up -d --build
   docker compose ps
   ```

The first build takes a few minutes. The Bash scripts (`sh scripts/dev-setup.sh`,
`sh scripts/e2e.sh`) also work on Windows from a WSL 2 shell, or from Git Bash for
`dev-setup.sh` once `jq` is installed (`winget install jqlang.jq`); `e2e.sh` also needs `curl`,
`unzip` and `python3`, so WSL is simpler for it.

#### Troubleshooting on Windows

| Symptom | Fix |
|---|---|
| `running scripts is disabled on this system` | Use `scripts\dev-setup.cmd`, or the `powershell -ExecutionPolicy Bypass -File ...` line above: neither changes the machine policy. |
| The setup script warns about CRLF line endings, or `minio-init` exits with `set: illegal option -` | The clone was made before `.gitattributes` existed, with `core.autocrlf=true`. Commit or stash your changes, then check the files out again: `git rm -r --cached -q .` followed by `git reset --hard`. |
| `docker: command not found`, or `error during connect` | Docker Desktop is not installed or not started. |
| `Bind for 127.0.0.1:443 failed: port is already allocated` | Another program uses port 443: set `BRIGHTFIELD_HTTPS_PORT=8443` in `.env`, run the setup script again (it writes `https://localhost:8443` in `WebFrontEnd/.env`), then `docker compose up -d --build` again and open <https://localhost:8443>. Same for port 8080 with `BRIGHTFIELD_HTTP_PORT`. |
| The browser warns that the connection is not private | Expected: the gateway uses a self-signed certificate for `localhost` (`api-gateway/certs/`, written by the setup script). Accept it once. |
| The web app loads but every API call fails (mixed content) | `WebFrontEnd/.env` was written before the gateway used HTTPS and still says `http://localhost:8080`. Run the setup script again (it replaces that URL), then `docker compose up -d --build web-frontend`. |
| `variable is not set ... run scripts/dev-setup.sh` | The setup script did not run from the root of this checkout, or failed: run `scripts\dev-setup.cmd` again and read its last line. |

### Then

Open <https://localhost> (frontend and public API; accept the self-signed certificate once).
RabbitMQ management: <http://localhost:15672>. Check the whole flow with `sh scripts/e2e.sh`.

Dashboards are optional: `docker compose --profile monitoring up -d` also starts Prometheus and
Grafana, on <http://localhost:3001>.

Stop with `docker compose down` (keeps the data), or
`docker compose down -v` to delete the volumes.
