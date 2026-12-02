import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient

from app.core.correlation import HEADER, CorrelationIdMiddleware
from app.core.errors import (
    ConflictError,
    FileTooLargeError,
    NotFoundError,
    RateLimitError,
    ServiceUnavailableError,
    UnsupportedFileTypeError,
    register_error_handlers,
)

CASES = [
    (NotFoundError("missing"), 404, "RESOURCE_NOT_FOUND", None),
    (ConflictError("dup"), 409, "CONFLICT", None),
    (FileTooLargeError("big"), 413, "FILE_TOO_LARGE", None),
    (UnsupportedFileTypeError("type"), 415, "UNSUPPORTED_FILE_TYPE", None),
    (RateLimitError("slow down", 30), 429, "RATE_LIMIT_EXCEEDED", "30"),
    (ServiceUnavailableError("down", 5), 503, "SERVICE_UNAVAILABLE", "5"),
]


def _client() -> TestClient:
    app = FastAPI()
    app.add_middleware(CorrelationIdMiddleware)
    register_error_handlers(app)

    @app.get("/raise/{index}")
    def raise_error(index: int) -> None:
        raise CASES[index][0]

    @app.get("/items/{item_id}")
    def item(item_id: int) -> dict:
        return {"id": item_id}

    return TestClient(app)


def test_unhandled_exception_is_500_with_unified_format_and_header() -> None:
    app = FastAPI()
    app.add_middleware(CorrelationIdMiddleware)
    register_error_handlers(app)

    @app.get("/boom")
    def boom() -> None:
        raise RuntimeError("secret detail")

    client = TestClient(app, raise_server_exceptions=False)

    response = client.get("/boom", headers={HEADER: "cid-500"})

    assert response.status_code == 500
    assert response.json() == {
        "error": {"code": "INTERNAL_ERROR", "message": "Internal server error."},
        "correlationId": "cid-500",
    }
    assert response.headers[HEADER] == "cid-500"
    assert "secret detail" not in response.text


@pytest.mark.parametrize("index", range(len(CASES)))
def test_app_errors_use_unified_format(index: int) -> None:
    _, status, code, retry_after = CASES[index]

    response = _client().get(f"/raise/{index}", headers={HEADER: "cid-1"})

    assert response.status_code == status
    assert response.json()["error"]["code"] == code
    assert response.json()["correlationId"] == "cid-1"
    assert response.headers.get("Retry-After") == retry_after


def test_validation_error_is_400_and_hides_input() -> None:
    response = _client().get("/items/secret-value")

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"
    assert "secret-value" not in response.text


def test_unknown_route_uses_unified_format() -> None:
    response = _client().get("/nope")

    assert response.status_code == 404
    assert response.json()["error"]["code"] == "RESOURCE_NOT_FOUND"
    assert response.json()["correlationId"] == response.headers[HEADER]
