"""Protection of the /internal/* endpoints, called only by other services on the backend network."""

from fastapi import Request

from app.errors import ApiError

# Traefik adds these headers to every request coming from outside (from the browser)
PROXY_HEADERS = ("X-Forwarded-For", "X-Forwarded-Host")


def internal_only(request: Request) -> None:
    """FastAPI dependency: answer 404, as if the route did not exist, when the call comes through Traefik.

    Same rule as the File Service (D12). Traefik must also never route /internal (see the README).
    """
    if any(header in request.headers for header in PROXY_HEADERS):
        raise ApiError(404, "RESOURCE_NOT_FOUND", "Resource not found.")