"""Best Practices Service - entry point of the FastAPI application."""

import json
from contextlib import asynccontextmanager
from typing import Annotated

from fastapi import Depends, FastAPI, Query

from app.auth import MARKETING_USER, PLATFORM_ADMIN, require_roles
from app.config import load_settings
from app.db import get_active_versions, get_guideline, init_db
from app.errors import ApiError, register_error_handlers
from app.internal import internal_only
from app.models import ActiveVersion, Channel, GuidelineResponse
from app.seed import seed_initial_guidelines

# A version is "v" followed by a number that does not start with 0: v1, v2, v10...
VERSION_PATTERN = r"^v[1-9][0-9]*$"
VersionQuery = Annotated[
    str | None,
    Query(pattern=VERSION_PATTERN, description="Pinned version, for example v2. Empty = active version."),
]


@asynccontextmanager
async def lifespan(app: FastAPI):
    """Runs once when the service starts (before yield) and when it stops (after yield)."""
    settings = load_settings()
    init_db(settings.database_path)
    seed_initial_guidelines(settings.database_path)
    yield


app = FastAPI(
    title="Best Practices Service",
    description="Owns the publishing guidelines of each channel (IGuidelines interface).",
    version="0.1.0",
    lifespan=lifespan,
)
register_error_handlers(app)


@app.get("/health/live", tags=["operations"])
def health_live() -> dict:
    """Liveness check: answers while the process is running."""
    return {"status": "UP"}


def find_guideline(channel: Channel, version: str | None) -> GuidelineResponse:
    """Load one guideline version from the database, or raise a 404 error."""
    settings = load_settings()
    row = get_guideline(settings.database_path, channel.value, version)
    if row is None:
        wanted = version or "active version"
        raise ApiError(404, "RESOURCE_NOT_FOUND", f"Guideline {channel.value} {wanted} was not found.")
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
)
def read_guideline(channel: Channel, version: VersionQuery = None) -> GuidelineResponse:
    """Return the active guidelines of a channel, or a pinned version (for users, with a JWT)."""
    return find_guideline(channel, version)


@app.get("/internal/v1/guidelines", tags=["internal"], dependencies=[Depends(internal_only)])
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
)
def read_guideline_internal(channel: Channel, version: VersionQuery = None) -> GuidelineResponse:
    """Same answer as the public route, for the workers (no user JWT, backend network only)."""
    return find_guideline(channel, version)
