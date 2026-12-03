"""Tests for the GET guidelines endpoint."""


def test_returns_the_active_guideline_of_a_channel(client, auth_headers):
    response = client.get("/api/v1/guidelines/LINKEDIN", headers=auth_headers)

    assert response.status_code == 200
    body = response.json()
    assert body["channel"] == "LINKEDIN"
    assert body["version"] == "v1"
    assert body["active"] is True
    assert body["formatSpecifications"]["POST"] == {"maxChars": 3000, "maxHashtags": 3}
    assert all(isinstance(rule, str) for rule in body["rules"])


def test_returns_a_pinned_version(client, auth_headers):
    response = client.get("/api/v1/guidelines/WEB?version=v1", headers=auth_headers)

    assert response.status_code == 200
    assert response.json()["version"] == "v1"


def test_unknown_channel_returns_400(client, auth_headers):
    response = client.get("/api/v1/guidelines/FACEBOOK", headers=auth_headers)

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"


def test_invalid_version_format_returns_400(client, auth_headers):
    response = client.get("/api/v1/guidelines/LINKEDIN?version=2", headers=auth_headers)

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"


def test_version_that_does_not_exist_returns_404(client, auth_headers):
    response = client.get("/api/v1/guidelines/LINKEDIN?version=v99", headers=auth_headers)

    assert response.status_code == 404
    assert response.json()["error"]["code"] == "RESOURCE_NOT_FOUND"


def test_error_returns_the_correlation_id_sent_by_the_caller(client, auth_headers):
    headers = {**auth_headers, "X-Correlation-ID": "test-123"}

    response = client.get("/api/v1/guidelines/LINKEDIN?version=v99", headers=headers)

    assert response.json()["correlationId"] == "test-123"
    assert response.headers["X-Correlation-ID"] == "test-123"