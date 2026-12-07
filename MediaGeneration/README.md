# Brightful Media Generation Worker

Python worker for `campaign.media`. Current agreed scope: one PNG IMAGE for each of LINKEDIN, INSTAGRAM, TIKTOK and WEB. VIDEO is intentionally unsupported.

## Setup
```bash
python -m venv .venv
# Windows: .venv\Scripts\activate
# macOS/Linux: source .venv/bin/activate
pip install -r requirements.txt
copy .env.example .env  # Windows PowerShell: Copy-Item .env.example .env
python -m unittest discover -s tests -v
python -m src.main
```

Configure `.env` with Alfredo's RabbitMQ credentials and Mohamed's File Service address/contract. Do not commit `.env`.

## Docker
```bash
docker build -t brightful-media-worker .
docker run --env-file .env brightful-media-worker
```

## Contracts
See `contracts/media-task.schema.json`, `contracts/media-result.schema.json`, `contracts/examples.json`, and `docs/INTEGRATION_CONTRACT.md`. These schemas are implementation proposals based on the architecture and Lalo's latest message; message types, run type, result routing and File Service idempotency metadata still require counterpart confirmation.

## Timing
`IMAGE_TASK_TIMEOUT_S` defaults to 600 seconds per attempt. It is not scaled by `TIME_SCALE`. Demo and real provider timeouts are separate configuration values. The demo provider is local PNG simulation, not real AI generation. The 120-second real provider timeout is a placeholder until a provider is selected and its adapter enforces the deadline.
