# Official slim Python 3.12 image (small, same version we use locally)
FROM python:3.12-slim

# Do not create .pyc files, and print logs immediately
ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1

# Folder inside the container where the service lives
WORKDIR /app

# Install libraries first, so Docker can reuse this step if only the code changes
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt

# Create a normal user (the service should not run as root) and the /data folder it can write to
RUN useradd --create-home appuser \
    && mkdir /data \
    && chown appuser /data

# Where things live inside the container:
# - the database on /data (a Docker volume, shared by nothing else)
# - the private key is NOT in the image: it is mounted read-only when the container starts
ENV DATABASE_PATH=/data/auth_db.sqlite3 \
    JWT_PRIVATE_KEY_PATH=/run/secrets/jwt_private.pem \
    FILE_SERVICE_URL=http://file-service:8080 \
    LOG_LEVEL=INFO

# Copy only the service code (and the scripts, to create the demo accounts with "docker exec")
COPY app ./app
COPY scripts ./scripts

USER appuser

# Documents the port the service listens on (does not open it to the outside)
EXPOSE 8080

# Docker checks every 10 s that the service is READY (database + signing key), not only alive.
# Traefik only sends traffic to healthy containers.
HEALTHCHECK --interval=10s --timeout=3s --start-period=20s --retries=3 \
    CMD python -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8080/health/ready', timeout=2)" || exit 1

# Start the server: 0.0.0.0 means "accept connections from outside the container"
# --no-access-log: our own JSON log line replaces the plain-text access log of uvicorn
CMD ["uvicorn", "app.main:app", "--host", "0.0.0.0", "--port", "8080", "--no-access-log"]
