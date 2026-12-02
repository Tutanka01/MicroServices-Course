"""Auth & Company Service - entry point of the FastAPI application."""

from fastapi import FastAPI

app = FastAPI(
    title="Auth & Company Service",
    description="Issues JWT access tokens (RS256) and manages companies, users and brand profiles.",
    version="0.1.0",
)


@app.get("/health/live", tags=["operations"])
def health_live() -> dict:
    """Liveness check: answers while the process is running."""
    return {"status": "UP"}