import json
import uuid

import structlog
from fastapi import FastAPI
from fastapi.testclient import TestClient

from app.config import Settings
from app.core.correlation import HEADER, CorrelationIdMiddleware
from app.core.logging import configure_logging
from app.main import create_app


def _client() -> TestClient:
    return TestClient(create_app())


def test_generates_correlation_id_when_missing() -> None:
    response = _client().get("/openapi.json")

    uuid.UUID(response.headers[HEADER])


def test_echoes_valid_correlation_id() -> None:
    response = _client().get("/openapi.json", headers={HEADER: "abc-123_X"})

    assert response.headers[HEADER] == "abc-123_X"


def test_replaces_invalid_correlation_id() -> None:
    for bad in ("x" * 65, "bad value!"):
        response = _client().get("/openapi.json", headers={HEADER: bad})

        uuid.UUID(response.headers[HEADER])


def test_log_line_is_json_with_correlation_id(capsys) -> None:
    configure_logging(Settings(service_name="cm-test", log_level="INFO"))
    app = FastAPI()
    app.add_middleware(CorrelationIdMiddleware)

    @app.get("/ping")
    def ping() -> dict:
        structlog.get_logger().info("pinged")
        return {}

    TestClient(app).get("/ping", headers={HEADER: "cid-1"})

    line = json.loads(capsys.readouterr().out.strip().splitlines()[-1])
    assert line["event"] == "pinged"
    assert line["correlation_id"] == "cid-1"
    assert line["service"] == "cm-test"
    assert line["level"] == "info"
    assert "timestamp" in line
