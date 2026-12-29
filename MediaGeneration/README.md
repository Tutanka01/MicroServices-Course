# Brightfield Media Generation Worker

Python worker for `campaign.media`. It draws one PNG image per channel (LINKEDIN, INSTAGRAM, TIKTOK, WEB), uploads it to the File Service and publishes the outcome on `campaign.results`.

The only image provider is a local simulation (Pillow, labelled "Simulated image"), not an AI model. Video is not supported.

## Run
The root `docker-compose.yml` of the repository starts the worker with the rest of the platform.

To run it alone, against a RabbitMQ and a File Service that are already up:
```bash
python -m venv .venv
# Windows: .venv\Scripts\activate
# macOS/Linux: source .venv/bin/activate
pip install -r requirements-dev.txt
cp .env.example .env  # Windows PowerShell: Copy-Item .env.example .env
python -m unittest discover -s tests -v
python -m src.main
```

`.env.example` lists every setting. Set the RabbitMQ password of the `media-worker` user and the File Service address. Do not commit `.env`.

## Docker
```bash
docker build -t brightfield/media-worker:dev .
docker run --env-file .env brightfield/media-worker:dev
```

The container writes only its heartbeat file (`/tmp/heartbeat`), so a read-only root filesystem with a `/tmp` tmpfs is enough.

## Operations
- **Health:** the worker touches the heartbeat file every 5 s; the image is unhealthy when the file is missing or older than 60 s. A demo task stalls it for 20 s at most.
- **Stop:** on SIGTERM the worker finishes the current task, stops consuming and closes the connection.
- **Logs:** one JSON line per event on stdout, with `taskId`, `jobId` and `correlationId` for task events.

## Contracts
`docs/INTEGRATION_CONTRACT.md` describes the exchanges with RabbitMQ and the File Service. The schemas and examples are in `contracts/` (`media-task.schema.json`, `campaign.task.*.schema.json`, `examples.json`).

## Timing
`IMAGE_TASK_TIMEOUT_S` (600 s) is the ceiling of one attempt; `TIME_SCALE` does not change it. With `WORKER_MODE=demo` the provider budget is 5 s and the File Service request timeout 10 s; with any other value they are 120 s and 30 s. The healthcheck limit is sized for demo mode only.
