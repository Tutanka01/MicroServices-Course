"""Tests for the JSON logs, the correlation id and the Prometheus metrics."""

import json

import pytest
from prometheus_client import REGISTRY

PASSWORD = "a-long-enough-password"


def log_lines(capsys):
    """The JSON log lines the service wrote during the test."""
    return [json.loads(line) for line in capsys.readouterr().out.splitlines() if line.startswith("{")]


def sample(name, **labels):
    """Current value of one metric (0 if it was never counted)."""
    return REGISTRY.get_sample_value(name, labels) or 0


def test_valid_correlation_id_is_kept_in_the_response_and_the_logs(client, capsys):
    response = client.get("/api/v1/company/profile", headers={"X-Correlation-ID": "job_42:task-7"})

    assert response.headers["X-Correlation-ID"] == "job_42:task-7"
    assert response.json()["correlationId"] == "job_42:task-7"
    request_logs = [line for line in log_lines(capsys) if line["event"] == "http_request"]
    assert request_logs[-1]["correlationId"] == "job_42:task-7"


@pytest.mark.parametrize("bad_id", ["has spaces", "x" * 129, "line\tbreak"])
def test_unsafe_correlation_id_is_replaced(client, bad_id):
    response = client.get("/health/live", headers={"X-Correlation-ID": bad_id})

    assert response.headers["X-Correlation-ID"] != bad_id
    assert len(response.headers["X-Correlation-ID"]) == 36  # a new UUID


def test_request_log_is_json_with_the_route_template(client, capsys):
    client.get("/internal/v1/companies/some-company/profile")

    line = [line for line in log_lines(capsys) if line["event"] == "http_request"][-1]
    assert line["service"] == "auth-company"
    assert line["level"] == "INFO"
    assert line["route"] == "/internal/v1/companies/{companyId}/profile"  # not the real id
    assert line["status"] == 404
    assert line["durationMs"] >= 0


def test_logs_never_contain_passwords_emails_or_tokens(client, register_and_login, capsys):
    _, headers = register_and_login()
    client.post("/api/v1/auth/login", json={"email": "ana@acme.test", "password": "wrong-password-123"})
    client.get("/api/v1/company/profile", headers=headers)

    output = capsys.readouterr().out
    token = headers["Authorization"].removeprefix("Bearer ")
    assert PASSWORD not in output
    assert "wrong-password-123" not in output
    assert "ana@acme.test" not in output
    assert token not in output
    assert '"event": "login_failed"' in output
    assert '"event": "login_succeeded"' in output


def test_login_metrics_count_successes_and_failures(client, register_and_login):
    _, _ = register_and_login()
    successes = sample("auth_logins_total", result="success")
    failures = sample("auth_logins_total", result="failure")

    client.post("/api/v1/auth/login", json={"email": "ana@acme.test", "password": PASSWORD})
    client.post("/api/v1/auth/login", json={"email": "ana@acme.test", "password": "wrong-password-123"})

    assert sample("auth_logins_total", result="success") == successes + 1
    assert sample("auth_logins_total", result="failure") == failures + 1


def test_metrics_endpoint_shows_requests_by_route_template(client):
    client.get("/internal/v1/companies/some-company/profile")

    response = client.get("/metrics")

    assert response.status_code == 200
    assert response.headers["content-type"].startswith("text/plain")
    assert 'route="/internal/v1/companies/{companyId}/profile"' in response.text
    assert "some-company" not in response.text  # ids never become metric labels


@pytest.mark.parametrize("header", ["X-Forwarded-For", "X-Forwarded-Host"])
def test_metrics_answer_404_through_traefik(client, header):
    assert client.get("/metrics", headers={header: "203.0.113.7"}).status_code == 404
