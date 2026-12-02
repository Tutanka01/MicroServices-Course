"""Application entry point of the Campaign Manager service."""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

from fastapi import APIRouter, FastAPI

from app import __version__
from app.api import health
from app.config import Settings, get_settings
from app.core.correlation import CorrelationIdMiddleware
from app.core.errors import register_error_handlers
from app.core.logging import configure_logging

API_PREFIX = "/api/v1"


@asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncIterator[None]:
    """Open and close shared resources (database, broker, background loops).

    Resources are added in later commits.
    """
    yield


def create_app(settings: Settings | None = None) -> FastAPI:
    """Build the FastAPI application."""
    settings = settings or get_settings()
    configure_logging(settings)

    app = FastAPI(
        title="Brightfield Campaign Manager",
        version=__version__,
        description="Manages campaigns, briefs and generation jobs.",
        lifespan=lifespan,
    )
    app.state.settings = settings
    app.add_middleware(CorrelationIdMiddleware)
    register_error_handlers(app)
    health.init_readiness_checks(app)

    app.include_router(health.router)

    api_router = APIRouter(prefix=API_PREFIX)
    app.include_router(api_router)

    return app


app = create_app()
