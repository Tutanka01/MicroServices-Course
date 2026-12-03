"""Liveness and readiness endpoints (Table 12).

- GET /health/live: the process is running.
- GET /health/ready: every registered dependency check passes (SQLite and RabbitMQ).
"""

import asyncio
from collections.abc import Awaitable, Callable

from fastapi import APIRouter, FastAPI, Request, Response, status

ReadinessCheck = Callable[[], Awaitable[bool]]

# Must stay below the Docker HEALTHCHECK timeout (3 s).
CHECK_TIMEOUT_S = 2.0

router = APIRouter(prefix="/health", tags=["health"])


def init_readiness_checks(app: FastAPI) -> None:
    """Create the empty registry of readiness checks."""
    app.state.readiness_checks = {}


def add_readiness_check(app: FastAPI, name: str, check: ReadinessCheck) -> None:
    """Register a dependency check used by /health/ready."""
    app.state.readiness_checks[name] = check


@router.get("/live", summary="Liveness probe")
async def live() -> dict[str, str]:
    """Return 200 while the process is running."""
    return {"status": "ok"}


@router.get(
    "/ready",
    summary="Readiness probe",
    responses={503: {"description": "A dependency check failed."}},
)
async def ready(request: Request, response: Response) -> dict[str, object]:
    """Return 200 when every dependency check passes, 503 otherwise."""
    checks: dict[str, ReadinessCheck] = request.app.state.readiness_checks
    outcomes = await asyncio.gather(*(_run_check(check) for check in checks.values()))
    results = dict(zip(checks.keys(), outcomes, strict=True))

    is_ready = all(results.values())
    if not is_ready:
        response.status_code = status.HTTP_503_SERVICE_UNAVAILABLE

    return {
        "status": "ready" if is_ready else "not_ready",
        "checks": {name: "ok" if passed else "failed" for name, passed in results.items()},
    }


async def _run_check(check: ReadinessCheck) -> bool:
    """Run one check with a timeout. Any error or timeout counts as a failure."""
    try:
        return bool(await asyncio.wait_for(check(), timeout=CHECK_TIMEOUT_S))
    except Exception:
        return False
