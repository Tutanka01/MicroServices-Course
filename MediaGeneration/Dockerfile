FROM python:3.12-slim
WORKDIR /app
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY . .
RUN useradd --create-home --uid 10001 worker && chown -R worker:worker /app
USER worker
# Stale after 60 s: a demo task stalls the heartbeat for 20 s at most (provider 5 + File Service connect 5 + read 10).
# shortcut: fits WORKER_MODE=demo only, raise it (above 150 s) when a real provider is added.
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 CMD python -c "import os,sys,time; sys.exit(time.time() - os.path.getmtime(os.getenv('HEARTBEAT_FILE', '/tmp/heartbeat')) > 60)"
CMD ["python", "-m", "src.main"]
