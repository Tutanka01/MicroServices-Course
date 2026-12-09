"""Application entry point of the Campaign Manager service."""

import asyncio
import contextlib
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from pathlib import Path

import structlog
from fastapi import APIRouter, Depends, FastAPI
from sqlalchemy.engine import make_url
from sqlalchemy.ext.asyncio import async_sessionmaker

from app import __version__
from app.api import briefs, campaigns, health, jobs, metrics, packages, responses
from app.background.dispatcher import dispatch_loop
from app.background.maintenance import maintenance_loop
from app.background.watchdog import watchdog_loop
from app.clients.auth import AuthClient
from app.clients.files import FilesClient
from app.clients.guidelines import GuidelinesClient
from app.config import Settings, get_settings
from app.core.correlation import CorrelationIdMiddleware
from app.core.errors import register_error_handlers
from app.core.logging import configure_logging
from app.core.metrics import MetricsMiddleware
from app.core.security import load_public_key
from app.db.database import create_engine, db_ready_check, init_db
from app.messaging.broker import RESULTS_QUEUE, Broker
from app.messaging.consumer import ResultConsumer
from app.services import analysis_service
from app.services.task_service import TASK_TYPES, TaskResults

API_PREFIX = "/api/v1"

log = structlog.get_logger()


@asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncIterator[None]:
    """Open and close shared resources (database, clients, broker, background loops)."""
    settings: Settings = app.state.settings
    if load_public_key(settings.jwt_public_key, settings.jwt_public_key_path) is None:
        log.warning("jwt_public_key_not_configured")  # every authenticated request will get 401
    db_file = make_url(settings.database_url).database
    if db_file:
        Path(db_file).parent.mkdir(parents=True, exist_ok=True)
    engine = create_engine(settings.database_url, settings.sqlite_busy_timeout_ms)
    await init_db(engine)
    app.state.engine = engine
    # expire_on_commit=False: reading an attribute after commit must not trigger a lazy load.
    app.state.sessionmaker = async_sessionmaker(engine, expire_on_commit=False)
    health.add_readiness_check(app, "database", db_ready_check(engine))
    # No readiness check on the other services: if one is down, its calls answer 503 (ADR-10).
    timeouts = (settings.http_connect_timeout_s, settings.http_read_timeout_s)
    app.state.files_client = FilesClient(
        settings.files_base_url, *timeouts, settings.upload_read_timeout_s
    )
    app.state.auth_client = AuthClient(settings.auth_base_url, *timeouts)
    app.state.guidelines_client = GuidelinesClient(settings.guidelines_base_url, *timeouts)
    stop = asyncio.Event()
    app.state.broker = broker = _start_broker(app, settings, stop)
    app.state.maintenance_task = asyncio.create_task(
        maintenance_loop(app.state.sessionmaker, settings, stop)
    )
    app.state.watchdog_task = asyncio.create_task(
        watchdog_loop(app.state.sessionmaker, settings, stop)
    )
    app.state.dispatch_wake = asyncio.Event()  # set by POST /generate
    app.state.dispatch_task = None
    if broker is not None:
        app.state.dispatch_task = asyncio.create_task(
            dispatch_loop(app.state.sessionmaker, broker, settings, stop, app.state.dispatch_wake)
        )
    try:
        yield
    finally:
        stop.set()
        await app.state.maintenance_task
        await app.state.watchdog_task
        if app.state.dispatch_task is not None:
            await app.state.dispatch_task
        if broker is not None:
            app.state.broker_task.cancel()  # do not wait for a connect attempt in progress
            with contextlib.suppress(asyncio.CancelledError):
                await app.state.broker_task
            await broker.close()
        for name in ("files_client", "auth_client", "guidelines_client"):
            await getattr(app.state, name).aclose()
        await engine.dispose()


def _start_broker(app: FastAPI, settings: Settings, stop: asyncio.Event) -> Broker | None:
    """Connect to RabbitMQ in the background, so startup never waits for the broker."""
    if not settings.rabbitmq_url:
        log.warning("rabbitmq_not_configured")  # nothing can be published or consumed
        return None
    broker = Broker(
        settings.rabbitmq_url,
        settings.rabbitmq_connect_timeout_s,
        settings.rabbitmq_reconnect_interval_s,
    )
    task_results = TaskResults(app.state.files_client)
    handlers = {analysis_service.TASK_TYPE: analysis_service.apply_result}
    handlers |= {task_type: task_results.apply for task_type in TASK_TYPES}
    consumer = ResultConsumer(app.state.sessionmaker, handlers)
    broker.set_consumer(RESULTS_QUEUE, consumer.on_message, settings.rabbitmq_prefetch_count)
    health.add_readiness_check(app, "rabbitmq", broker.ready_check)
    app.state.broker_task = asyncio.create_task(broker.connect_until_ready(stop))
    return broker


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
    app.add_middleware(MetricsMiddleware)  # outermost: also times the correlation middleware
    register_error_handlers(app)
    health.init_readiness_checks(app)

    app.include_router(health.router)
    app.include_router(metrics.router)

    api_router = APIRouter(prefix=API_PREFIX, dependencies=[Depends(responses.BEARER)])
    api_router.include_router(campaigns.router)
    api_router.include_router(briefs.router)
    api_router.include_router(jobs.router)
    api_router.include_router(packages.router)
    app.include_router(api_router)
    responses.without_422(app)

    return app


app = create_app()
