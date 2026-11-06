"""Best Practices Service - entry point of the FastAPI application."""

from fastapi import FastAPI

app = FastAPI(
    title="Best Practices Service",
    description="Owns the publishing guidelines of each channel (IGuidelines interface).",
    version="0.1.0",
)


@app.get("/health/live", tags=["operations"])
def health_live() -> dict:
    """Liveness check: answers while the process is running."""
    return {"status": "UP"}