FROM python:3.12-slim

# Do not create .pyc files (read-only root filesystem), and print logs immediately
ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1

WORKDIR /app

# Install libraries first, so Docker can reuse this step if only the code changes
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt \
    && useradd --create-home appuser

COPY src/ ./src/

# Default URLs (overridden by docker-compose). RABBITMQ_URL holds a password: no default.
ENV FILE_SERVICE_URL="http://file-service:8080" \
    LLM_SERVICE_URL="http://llm-api:8080"

USER appuser

# The worker has no port: its event loop touches the heartbeat file every 5 s
HEALTHCHECK --interval=10s --timeout=3s --start-period=20s --retries=3 \
    CMD python -c "import os, sys, time; sys.exit(time.time() - os.path.getmtime(os.getenv('HEARTBEAT_FILE', '/tmp/heartbeat')) > 30)"

CMD ["python", "-m", "src.main"]
