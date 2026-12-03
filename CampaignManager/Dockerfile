# Campaign Manager image: official slim Python 3.12, running as a normal user.
# Nothing secret is baked in: settings come from the environment at run time
# (RABBITMQ_URL with its password from an env file) and the JWT public key is mounted read-only.
FROM python:3.12-slim

# Do not create .pyc files (the root filesystem is read-only), and print logs immediately
ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1

WORKDIR /app

# Install libraries first, so Docker can reuse this step if only the code changes
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt

# A normal user (the service must not run as root) and the /data folder it writes to.
# A new named volume copies this owner, so the user can write to it.
RUN useradd --create-home appuser \
    && mkdir /data \
    && chown appuser /data

# campaign_db lives on /data (a volume shared by the replicas, SAD ADR-03)
ENV DATABASE_URL=sqlite+aiosqlite:////data/campaign.db

# Only the service code
COPY app ./app

USER appuser

# Single port: public API, health and metrics. Only /api/v1/campaigns is routed by the gateway.
EXPOSE 8080
VOLUME ["/data"]

# Liveness only: a replica whose broker or database is down is still alive, and restarting it
# would not help. The gateway stops routing to it through /health/ready instead.
HEALTHCHECK --interval=10s --timeout=3s --start-period=20s --retries=3 \
    CMD python -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8080/health/live', timeout=2)" || exit 1

# --no-access-log: our own JSON log line replaces the plain-text access log of uvicorn
CMD ["uvicorn", "app.main:app", "--host", "0.0.0.0", "--port", "8080", "--no-access-log"]
