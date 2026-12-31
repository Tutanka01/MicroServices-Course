"""Best Practices Service - entry point of the FastAPI application."""

import asyncio
import json
from contextlib import asynccontextmanager
from typing import Annotated

from fastapi import Depends, FastAPI, Query
from fastapi.responses import JSONResponse, Response
from prometheus_client import CONTENT_TYPE_LATEST, generate_latest

from app.auth import MARKETING_USER, PLATFORM_ADMIN, CurrentUser, require_roles
from app.config import load_settings
from app.db import (
    database_is_ready,
    get_active_versions,
    get_guideline,
    init_db,
    list_changes,
    list_versions,
    publish_version,
)
from app.errors import ApiError, register_error_handlers
from app.internal import internal_only
from app.models import (
    CHANNEL_ASSETS,
    ActiveVersion,
    Channel,
    ChangeStatus,
    DetectedChange,
    GuidelinePublish,
    GuidelineResponse,
    VersionSummary,
)
from app.observability import VERSIONS_PUBLISHED, add_observability, log_event, setup_logging
from app.poller import poll_forever
from app.responses import errors, without_422
from app.seed import seed_initial_guidelines

# Every route with a JWT can answer these (503: the public key cannot be read)
TOKEN_ERRORS = {"INVALID_TOKEN": 401, "INSUFFICIENT_ROLE": 403, "SERVICE_UNAVAILABLE": 503}

# A version is "v" followed by a number that does not start with 0: v1, v2, v10...
VERSION_PATTERN = r"^v[1-9][0-9]*$"
VersionQuery = Annotated[
    str | None,
    Query(pattern=VERSION_PATTERN, description="Pinned version, for example v2. Empty = active version."),
]


@asynccontextmanager
async def lifespan(app: FastAPI):
    """Runs once when the service starts (before yield) and when it stops (after yield)."""
    setup_logging()
    settings = load_settings()
    init_db(settings.database_path)
    seed_initial_guidelines(settings.database_path)
    poller = None
    if settings.poller_enabled:
        # Runs in the background next to the API (one replica only: architecture document, Table 11)
        poller = asyncio.create_task(
            poll_forever(settings.database_path, settings.sources_path, settings.poll_interval_seconds)
        )
    log_event("service_started", pollerEnabled=settings.poller_enabled)
    yield
    if poller is not None:
        poller.cancel()
    log_event("service_stopped")


app = FastAPI(
    title="Best Practices Service",
    description="Owns the publishing guidelines of each channel (IGuidelines interface).",
    version="0.1.0",
    lifespan=lifespan,
)
register_error_handlers(app)
add_observability(app)
without_422(app)


@app.get("/health/live", tags=["operations"])
def health_live() -> dict:
    """Liveness check: answers while the process is running."""
    return {"status": "UP"}


@app.get("/health/ready", tags=["operations"], responses={503: {"description": "The database is not available."}})
def health_ready() -> JSONResponse:
    """Readiness check: 200 only when the database can be read and written, else 503."""
    settings = load_settings()
    database = "UP" if database_is_ready(settings.database_path) else "DOWN"
    return JSONResponse(
        status_code=200 if database == "UP" else 503,
        content={"status": database, "checks": {"database": database}},
    )


@app.get("/metrics", include_in_schema=False, dependencies=[Depends(internal_only)])
def metrics() -> Response:
    """Prometheus metrics (requests, times, poller checks...). Read by Prometheus on the backend network."""
    return Response(generate_latest(), media_type=CONTENT_TYPE_LATEST)


def find_guideline(channel: Channel, version: str | None) -> GuidelineResponse:
    """Load one guideline version from the database, or raise a 404 error."""
    settings = load_settings()
    row = get_guideline(settings.database_path, channel.value, version)
    if row is None:
        wanted = version or "active version"
        raise ApiError(404, "RESOURCE_NOT_FOUND", f"Guideline {channel.value} {wanted} was not found.")
    return to_guideline_response(row)


def to_guideline_response(row) -> GuidelineResponse:
    """Turn a guideline_versions row into the API shape."""
    return GuidelineResponse(
        channel=row["channel"],
        version=row["version"],
        rules=json.loads(row["rules"]),
        formatSpecifications=json.loads(row["format_specifications"]),
        changeNote=row["change_note"],
        publishedAt=row["published_at"],
        active=bool(row["is_active"]),
    )


@app.get(
    "/api/v1/guidelines/{channel}",
    tags=["guidelines"],
    response_model_exclude_none=True,
    dependencies=[Depends(require_roles(MARKETING_USER, PLATFORM_ADMIN))],
    responses=errors(VALIDATION_ERROR=400, RESOURCE_NOT_FOUND=404, **TOKEN_ERRORS),
)
def read_guideline(channel: Channel, version: VersionQuery = None) -> GuidelineResponse:
    """Return the active guidelines of a channel, or a pinned version (for users, with a JWT)."""
    return find_guideline(channel, version)


@app.get(
    "/internal/v1/guidelines",
    tags=["internal"],
    dependencies=[Depends(internal_only)],
    responses=errors(RESOURCE_NOT_FOUND=404),
)
def list_active_versions() -> list[ActiveVersion]:
    """The active version of every channel. The campaign-manager pins them when a job starts (BR5)."""
    settings = load_settings()
    rows = get_active_versions(settings.database_path)
    return [ActiveVersion(channel=row["channel"], version=row["version"]) for row in rows]


@app.get(
    "/internal/v1/guidelines/{channel}",
    tags=["internal"],
    response_model_exclude_none=True,
    dependencies=[Depends(internal_only)],
    responses=errors(VALIDATION_ERROR=400, RESOURCE_NOT_FOUND=404),
)
def read_guideline_internal(channel: Channel, version: VersionQuery = None) -> GuidelineResponse:
    """Same answer as the public route, for the workers (no user JWT, backend network only)."""
    return find_guideline(channel, version)


@app.get(
    "/api/v1/guidelines/{channel}/versions",
    tags=["guidelines"],
    dependencies=[Depends(require_roles(MARKETING_USER, PLATFORM_ADMIN))],
    responses=errors(VALIDATION_ERROR=400, **TOKEN_ERRORS),
)
def read_version_history(channel: Channel) -> list[VersionSummary]:
    """All the versions of a channel, newest first."""
    settings = load_settings()
    return [
        VersionSummary(
            version=row["version"],
            changeNote=row["change_note"],
            publishedAt=row["published_at"],
            active=bool(row["is_active"]),
        )
        for row in list_versions(settings.database_path, channel.value)
    ]


@app.put(
    "/api/v1/admin/guidelines/{channel}",
    tags=["admin"],
    response_model_exclude_none=True,
    responses=errors(VALIDATION_ERROR=400, **TOKEN_ERRORS),
)
def publish_guideline(
    channel: Channel,
    body: GuidelinePublish,
    user: Annotated[CurrentUser, Depends(require_roles(PLATFORM_ADMIN))],
) -> GuidelineResponse:
    """Publish the next version of a channel and make it active (platform_admin only)."""
    # Only the assets this channel really has (same catalogue as the generation-worker)
    not_allowed = set(body.formatSpecifications) - CHANNEL_ASSETS[channel]
    if not_allowed:
        names = ", ".join(sorted(not_allowed))
        raise ApiError(400, "VALIDATION_ERROR", f"{channel.value} has no asset {names}.")
    specs = {kind.value: spec.model_dump(exclude_none=True) for kind, spec in body.formatSpecifications.items()}
    settings = load_settings()
    row = publish_version(
        settings.database_path, channel.value, json.dumps(body.rules), json.dumps(specs), body.changeNote, user.user_id
    )
    VERSIONS_PUBLISHED.labels(channel.value).inc()
    log_event("guideline_published", channel=channel.value, version=row["version"], userId=user.user_id)
    return to_guideline_response(row)


@app.get(
    "/api/v1/admin/guidelines/changes",
    tags=["admin"],
    response_model_exclude_none=True,
    dependencies=[Depends(require_roles(PLATFORM_ADMIN))],
    responses=errors(VALIDATION_ERROR=400, **TOKEN_ERRORS),
)
def read_detected_changes(status: ChangeStatus | None = None) -> list[DetectedChange]:
    """Changes the poller found in the public sources, newest first (platform_admin only)."""
    settings = load_settings()
    return [
        DetectedChange(
            id=row["id"],
            channel=row["channel"],
            sourceUrl=row["source_url"],
            oldHash=row["old_hash"],
            newHash=row["new_hash"],
            detectedAt=row["detected_at"],
            status=row["status"],
            reviewedInVersion=row["reviewed_in_version"],
        )
        for row in list_changes(settings.database_path, status.value if status else None)
    ]
