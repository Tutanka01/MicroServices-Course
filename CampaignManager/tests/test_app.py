from fastapi.testclient import TestClient

from app import __version__
from app.main import create_app


def test_app_starts_and_serves_openapi() -> None:
    with TestClient(create_app()) as client:
        response = client.get("/openapi.json")

    assert response.status_code == 200
    info = response.json()["info"]
    assert info["title"] == "Brightfield Campaign Manager"
    assert info["version"] == __version__
