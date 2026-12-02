"""Auth & Company Service - entry point of the FastAPI application."""

from contextlib import asynccontextmanager

from fastapi import FastAPI

from app.config import load_settings
from app.db import init_db


@asynccontextmanager
async def lifespan(app: FastAPI):
    """Runs once when the service starts (before yield) and when it stops (after yield)."""
    settings = load_settings()
    init_db(settings.database_path)
    yield


app = FastAPI(
    title="Auth & Company Service",
    description="Issues JWT access tokens (RS256) and manages companies, users and brand profiles.",
    version="0.1.0",
    lifespan=lifespan,
)


@app.get("/health/live", tags=["operations"])
def health_live() -> dict:
    """Liveness check: answers while the process is running."""
    return {"status": "UP"}