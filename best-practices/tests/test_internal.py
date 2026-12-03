"""Tests for the /internal/v1/guidelines routes (called by other services, without a user JWT)."""

import pytest


def test_list_returns_the_active_version_of_every_channel(client):
    response = client.get("/internal/v1/guidelines")

    assert response.status_code == 200
    assert response.json() == [
        {"channel": "INSTAGRAM", "version": "v1"},
        {"channel": "LINKEDIN", "version": "v1"},
        {"channel": "TIKTOK", "version": "v1"},
        {"channel": "WEB", "version": "v1"},
    ]


def test_one_channel_without_a_jwt(client):
    response = client.get("/internal/v1/guidelines/LINKEDIN")

    assert response.status_code == 200
    body = response.json()
    assert (body["channel"], body["version"], body["active"]) == ("LINKEDIN", "v1", True)
    assert body["formatSpecifications"]["POST"] == {"maxChars": 3000, "maxHashtags": 3}


def test_pinned_version(client):
    response = client.get("/internal/v1/guidelines/WEB", params={"version": "v1"})

    assert response.status_code == 200
    assert response.json()["version"] == "v1"


def test_unknown_version_returns_404(client):
    response = client.get("/internal/v1/guidelines/WEB", params={"version": "v99"})

    assert response.status_code == 404
    assert response.json()["error"]["code"] == "RESOURCE_NOT_FOUND"


@pytest.mark.parametrize("url", ["/internal/v1/guidelines/FACEBOOK", "/internal/v1/guidelines/WEB?version=2"])
def test_bad_channel_or_version_returns_400(client, url):
    assert client.get(url).status_code == 400


@pytest.mark.parametrize("header", ["X-Forwarded-For", "X-Forwarded-Host"])
@pytest.mark.parametrize("path", ["/internal/v1/guidelines", "/internal/v1/guidelines/LINKEDIN"])
def test_internal_routes_answer_404_through_traefik(client, header, path):
    response = client.get(path, headers={header: "203.0.113.7"})

    assert response.status_code == 404
    assert response.json()["error"]["code"] == "RESOURCE_NOT_FOUND"


def test_public_route_still_needs_a_jwt(client):
    assert client.get("/api/v1/guidelines/LINKEDIN").status_code == 401
