import json
import sqlite3

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy.engine import make_url

from app.config import Settings
from app.main import create_app
from tests.utils.fakes import SUMMARY, FakeAuth, FakeGuidelines
from tests.utils.tokens import COMPANY_ID, generate_keypair, make_token

PRIVATE, PUBLIC = generate_keypair()
OTHER_COMPANY = "b1111111-1111-4111-8111-111111111111"


@pytest.fixture
def app() -> FastAPI:
    return create_app(Settings(jwt_public_key=PUBLIC, jwt_public_key_path=None))


def _auth(**overrides: object) -> dict:
    return {"Authorization": f"Bearer {make_token(PRIVATE, **overrides)}"}


def _sql(app: FastAPI, sql: str, params: tuple = ()) -> list:
    connection = sqlite3.connect(make_url(app.state.settings.database_url).database)
    try:
        rows = connection.execute(sql, params).fetchall()
        connection.commit()
        return rows
    finally:  # Windows keeps the file locked until the connection is closed
        connection.close()


def _job(app: FastAPI, client: TestClient, channels: list[str], media: bool) -> tuple[str, str]:
    """Create a campaign with an analysed brief and a job; return (campaignId, jobId)."""
    app.state.auth_client = FakeAuth()
    app.state.guidelines_client = FakeGuidelines()
    body = {"name": "Launch", "channels": channels}
    campaign_id = client.post("/api/v1/campaigns", json=body, headers=_auth()).json()["campaignId"]
    _sql(
        app,
        "INSERT INTO briefs (id, campaign_id, company_id, file_id, filename, content_type,"
        " size_bytes, analysis_status, analysis_summary, uploaded_at)"
        " VALUES (?, ?, ?, 'file_1', 'b.pdf', 'application/pdf', 10, 'ANALYSED', ?,"
        " '2026-12-03 10:00:00.000000')",
        (f"brf_{campaign_id}", campaign_id, COMPANY_ID, json.dumps(SUMMARY)),
    )
    job_id = client.post(
        f"/api/v1/campaigns/{campaign_id}/generate",
        json={"includeMedia": media},
        headers={**_auth(), "Idempotency-Key": f"k-{campaign_id}"},
    ).json()["jobId"]
    return campaign_id, job_id


def test_new_job_has_every_task_pending(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id, job_id = _job(app, client, ["LINKEDIN", "WEB"], media=True)
        response = client.get(f"/api/v1/campaigns/{campaign_id}/jobs/{job_id}", headers=_auth())

    assert response.status_code == 200
    body = response.json()
    assert body["jobId"] == job_id
    assert body["campaignId"] == campaign_id
    assert body["status"] == "QUEUED"
    assert body["includeMedia"] is True
    assert body["progress"] == {"total": 6, "succeeded": 0, "failed": 0, "pending": 6}
    assert [(t["channel"], t["assetKind"]) for t in body["tasks"]] == [
        ("LINKEDIN", "POST"),
        ("LINKEDIN", "ARTICLE"),
        ("LINKEDIN", "IMAGE"),
        ("WEB", "BLOG_ARTICLE"),
        ("WEB", "META_DESCRIPTION"),
        ("WEB", "IMAGE"),
    ]
    first = body["tasks"][0]
    assert first["taskId"].startswith("task_")
    assert (first["status"], first["attempt"], first["run"], first["error"]) == (
        "PENDING",
        0,
        1,
        None,
    )
    assert body["createdAt"] is not None
    assert body["startedAt"] is None
    assert body["finishedAt"] is None


def test_progress_counts_finished_tasks_and_shows_errors(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id, job_id = _job(app, client, ["WEB"], media=False)
        tasks = [r[0] for r in _sql(app, "SELECT id FROM tasks ORDER BY rowid")]
        _sql(app, "UPDATE tasks SET status = 'SUCCEEDED' WHERE id = ?", (tasks[0],))
        _sql(
            app,
            "UPDATE tasks SET status = 'FAILED', error_code = 'AI_PROVIDER_TIMEOUT',"
            " error_message = 'The provider did not respond in time.' WHERE id = ?",
            (tasks[1],),
        )
        # The packaging task is not an asset: it must not change the progress.
        _sql(
            app,
            "INSERT INTO tasks (id, job_id, company_id, task_type, status, attempt, run)"
            " VALUES ('task_pkg', ?, ?, 'PACKAGING', 'PENDING', 0, 1)",
            (job_id, COMPANY_ID),
        )
        body = client.get(f"/api/v1/campaigns/{campaign_id}/jobs/{job_id}", headers=_auth()).json()

    assert body["progress"] == {"total": 2, "succeeded": 1, "failed": 1, "pending": 0}
    assert body["tasks"][1]["error"] == {
        "code": "AI_PROVIDER_TIMEOUT",
        "message": "The provider did not respond in time.",
    }
    assert body["tasks"][2]["taskType"] == "PACKAGING"


@pytest.mark.parametrize("case", ["other_company", "wrong_campaign", "unknown_job"])
def test_job_not_visible_is_404(app: FastAPI, case: str) -> None:
    with TestClient(app) as client:
        campaign_id, job_id = _job(app, client, ["WEB"], media=False)
        if case == "other_company":
            url, headers = (
                f"/api/v1/campaigns/{campaign_id}/jobs/{job_id}",
                _auth(companyId=OTHER_COMPANY),
            )
        elif case == "wrong_campaign":
            other_campaign, _ = _job(app, client, ["WEB"], media=False)
            url, headers = f"/api/v1/campaigns/{other_campaign}/jobs/{job_id}", _auth()
        else:
            url, headers = f"/api/v1/campaigns/{campaign_id}/jobs/job_unknown", _auth()
        response = client.get(url, headers=headers)

    assert response.status_code == 404
    assert response.json()["error"]["code"] == "RESOURCE_NOT_FOUND"


def test_platform_admin_cannot_read_jobs(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id, job_id = _job(app, client, ["WEB"], media=False)
        response = client.get(
            f"/api/v1/campaigns/{campaign_id}/jobs/{job_id}", headers=_auth(role="platform_admin")
        )

    assert response.status_code == 403


def test_succeeded_task_lists_its_output_files(app: FastAPI) -> None:
    output = {
        "fileId": "file_abcdefghijklmnopqrstuvwxyz",
        "kind": "asset",
        "contentType": "text/markdown",
        "sizeBytes": 42,
    }
    with TestClient(app) as client:
        campaign_id, job_id = _job(app, client, ["WEB"], media=False)
        tasks = [r[0] for r in _sql(app, "SELECT id FROM tasks ORDER BY rowid")]
        _sql(
            app,
            "UPDATE tasks SET status = 'SUCCEEDED', output_files = ? WHERE id = ?",
            (json.dumps([output, {"broken": True}]), tasks[0]),
        )
        body = client.get(f"/api/v1/campaigns/{campaign_id}/jobs/{job_id}", headers=_auth()).json()

    assert body["tasks"][0]["outputs"] == [output]  # an invalid stored item is skipped
    assert body["tasks"][1]["outputs"] == []


def test_list_jobs_newest_first_with_progress(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id, first_job = _job(app, client, ["WEB"], media=False)
        second_job = client.post(
            f"/api/v1/campaigns/{campaign_id}/generate",
            json={"includeMedia": True},
            headers={**_auth(), "Idempotency-Key": "second"},
        ).json()["jobId"]
        _sql(app, "UPDATE jobs SET created_at = '2026-12-03 09:00:00.000000' WHERE id = ?",
             (first_job,))  # fmt: skip
        _sql(app, "UPDATE tasks SET status = 'FAILED' WHERE job_id = ?", (first_job,))
        listed = client.get(f"/api/v1/campaigns/{campaign_id}/jobs", headers=_auth())
        campaign = client.get(f"/api/v1/campaigns/{campaign_id}", headers=_auth()).json()
        page = client.get("/api/v1/campaigns", headers=_auth()).json()
        hidden = client.get(
            f"/api/v1/campaigns/{campaign_id}/jobs", headers=_auth(companyId=OTHER_COMPANY)
        )

    assert listed.status_code == 200
    items = listed.json()["items"]
    assert [i["jobId"] for i in items] == [second_job, first_job]
    assert items[0]["includeMedia"] is True
    assert items[0]["progress"] == {"total": 3, "succeeded": 0, "failed": 0, "pending": 3}
    assert items[1]["progress"] == {"total": 2, "succeeded": 0, "failed": 2, "pending": 0}
    assert "tasks" not in items[0]
    assert campaign["latestJob"]["jobId"] == second_job
    assert campaign["latestJob"]["status"] == "QUEUED"
    assert page["items"][0]["latestJob"] == campaign["latestJob"]
    assert hidden.status_code == 404
