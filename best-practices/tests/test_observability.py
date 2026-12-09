"""Tests for the JSON logs, the correlation id and the Prometheus metrics."""

import json

import pytest
from prometheus_client import REGISTRY

from app.db import init_db
from app.poller import run_once


def log_lines(capsys):
    """The JSON log lines the service wrote during the test."""
    return [json.loads(line) for line in capsys.readouterr().out.splitlines() if line.startswith("{")]


def sample(name, **labels):
    """Current value of one metric (0 if it was never counted)."""
    return REGISTRY.get_sample_value(name, labels) or 0


@pytest.fixture
def admin_headers(make_token):
    return {"Authorization": f"Bearer {make_token(role='platform_admin')}"}


def test_valid_correlation_id_is_kept_in_the_response_and_the_logs(client, capsys):
    response = client.get("/api/v1/guidelines/LINKEDIN", headers={"X-Correlation-ID": "job_42:task-7"})

    assert response.status_code == 401
    assert response.headers["X-Correlation-ID"] == "job_42:task-7"
    assert response.json()["correlationId"] == "job_42:task-7"
    request_logs = [line for line in log_lines(capsys) if line["event"] == "http_request"]
    assert request_logs[-1]["correlationId"] == "job_42:task-7"


def test_successful_answer_also_returns_the_correlation_id(client, auth_headers):
    response = client.get("/api/v1/guidelines/WEB", headers={**auth_headers, "X-Correlation-ID": "abc-123"})

    assert response.status_code == 200
    assert response.headers["X-Correlation-ID"] == "abc-123"


@pytest.mark.parametrize("bad_id", ["has spaces", "x" * 129, "line\tbreak", '{"fake": "json"}'])
def test_unsafe_correlation_id_is_replaced(client, bad_id):
    response = client.get("/api/v1/guidelines/WEB", headers={"X-Correlation-ID": bad_id})

    assert response.headers["X-Correlation-ID"] != bad_id
    assert response.json()["correlationId"] == response.headers["X-Correlation-ID"]
    assert len(response.headers["X-Correlation-ID"]) == 36  # a new UUID


def test_request_log_is_json_with_the_route_template(client, auth_headers, capsys):
    client.get("/api/v1/guidelines/TIKTOK?version=v1", headers=auth_headers)

    line = [line for line in log_lines(capsys) if line["event"] == "http_request"][-1]
    assert line["service"] == "best-practices"
    assert line["level"] == "INFO"
    assert line["route"] == "/api/v1/guidelines/{channel}"  # not the real channel
    assert line["status"] == 200
    assert line["durationMs"] >= 0


def test_logs_never_contain_the_token(client, auth_headers, capsys):
    client.get("/api/v1/guidelines/WEB", headers=auth_headers)

    output = capsys.readouterr().out
    assert auth_headers["Authorization"].removeprefix("Bearer ") not in output


def test_publishing_is_logged_and_counted(client, admin_headers, capsys):
    before = sample("bp_guideline_versions_published_total", channel="WEB")
    body = {"rules": ["Short articles."], "formatSpecifications": {}, "changeNote": "Test."}

    client.put("/api/v1/admin/guidelines/WEB", json=body, headers=admin_headers)

    assert sample("bp_guideline_versions_published_total", channel="WEB") == before + 1
    [line] = [line for line in log_lines(capsys) if line["event"] == "guideline_published"]
    assert (line["channel"], line["version"]) == ("WEB", "v2")


def test_poller_round_is_logged_with_its_own_id_and_counted(tmp_path, capsys):
    from app.observability import setup_logging

    setup_logging()
    database_path = str(tmp_path / "poll.sqlite3")
    init_db(database_path)
    sources = tmp_path / "sources.json"
    sources.write_text(json.dumps({"LINKEDIN": ["http://a.test/1"], "WEB": ["http://a.test/2"]}), encoding="utf-8")
    pages = {"http://a.test/1": "<p>old</p>"}

    def fetch(url):
        if url not in pages:
            raise ConnectionError()
        return pages[url]

    ok, errors = sample("bp_source_checks_total", result="ok"), sample("bp_source_checks_total", result="error")
    changes = sample("bp_source_changes_total", channel="LINKEDIN")
    run_once(database_path, str(sources), fetch)
    pages["http://a.test/1"] = "<p>new</p>"
    run_once(database_path, str(sources), fetch)

    assert sample("bp_source_checks_total", result="ok") == ok + 2
    assert sample("bp_source_checks_total", result="error") == errors + 2
    assert sample("bp_source_changes_total", channel="LINKEDIN") == changes + 1
    lines = log_lines(capsys)
    finished = [line for line in lines if line["event"] == "poll_finished"]
    assert [(f["checked"], f["changed"], f["errors"]) for f in finished] == [(2, 0, 1), (2, 1, 1)]
    assert all(f["correlationId"].startswith("poll-") for f in finished)
    assert finished[0]["correlationId"] != finished[1]["correlationId"]  # one id per round
    [change] = [line for line in lines if line["event"] == "source_change_detected"]
    assert change["correlationId"] == finished[1]["correlationId"]


def test_metrics_endpoint_shows_requests_by_route_template(client, auth_headers):
    client.get("/api/v1/guidelines/INSTAGRAM", headers=auth_headers)

    response = client.get("/metrics")

    assert response.status_code == 200
    assert response.headers["content-type"].startswith("text/plain")
    assert 'route="/api/v1/guidelines/{channel}"' in response.text
    assert "bp_source_checks_total" in response.text


@pytest.mark.parametrize("header", ["X-Forwarded-For", "X-Forwarded-Host"])
def test_metrics_answer_404_through_traefik(client, header):
    assert client.get("/metrics", headers={header: "203.0.113.7"}).status_code == 404
