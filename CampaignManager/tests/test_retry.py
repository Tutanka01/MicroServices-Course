import sqlite3

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy import select
from sqlalchemy.engine import make_url

from app.config import Settings
from app.db.models import Campaign, Job, Task
from app.main import create_app
from app.services import dispatch_service
from tests.utils.fakes import SUMMARY
from tests.utils.messages import run_with_db
from tests.utils.tokens import COMPANY_ID, generate_keypair, make_token

PRIVATE, PUBLIC = generate_keypair()
OTHER_COMPANY = "b1111111-1111-4111-8111-111111111111"
FINISHED = "2026-12-03 10:30:00.000000"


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


def _seed(client: TestClient, app: FastAPI, job_status: str = "PARTIALLY_SUCCEEDED") -> str:
    """A campaign with one finished job: t_ok succeeded, t_bad and t_bad2 failed."""
    body = {"name": "Launch", "channels": ["LINKEDIN"]}
    campaign_id = client.post("/api/v1/campaigns", json=body, headers=_auth()).json()["campaignId"]
    finished = FINISHED if job_status in ("PARTIALLY_SUCCEEDED", "FAILED", "SUCCEEDED") else None
    _sql(
        app,
        "INSERT INTO jobs (id, campaign_id, company_id, created_by, status, include_media,"
        " brand_profile_version, created_at, started_at, finished_at, package_file_id)"
        " VALUES ('job_1', ?, ?, 'usr_1', ?, 0, 'brand_v3', '2026-12-03 10:00:00.000000',"
        " '2026-12-03 10:01:00.000000', ?, 'fil_zip')",
        (campaign_id, COMPANY_ID, job_status, finished),
    )
    for task_id, status, code in (("t_ok", "SUCCEEDED", None), ("t_bad", "FAILED", "X"),
                                  ("t_bad2", "FAILED", "Y")):  # fmt: skip
        _sql(
            app,
            "INSERT INTO tasks (id, job_id, company_id, task_type, channel, asset_kind, status,"
            " attempt, run, error_code, error_message, finished_at)"
            " VALUES (?, 'job_1', ?, 'TEXT_GENERATION', 'LINKEDIN', 'POST', ?, 4, 1, ?, ?, ?)",
            (task_id, COMPANY_ID, status, code, code and "Failed.", FINISHED),
        )
    return campaign_id


def _retry(client: TestClient, campaign_id: str, body: dict | None = None, **auth):
    url = f"/api/v1/campaigns/{campaign_id}/retry"
    return client.post(url, json=body, headers=_auth(**auth))


def _tasks(app: FastAPI) -> dict:
    rows = _sql(app, "SELECT id, status, run, attempt, error_code FROM tasks")
    return {row[0]: row[1:] for row in rows}


def test_retry_runs_every_failed_asset_again(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _seed(client, app)
        response = _retry(client, campaign_id)

    assert response.status_code == 202
    assert response.json() == {
        "jobId": "job_1",
        "status": "QUEUED",
        "statusUrl": f"/api/v1/campaigns/{campaign_id}/jobs/job_1",
    }
    assert _tasks(app) == {
        "t_ok": ("SUCCEEDED", 1, 4, None),  # untouched
        "t_bad": ("PENDING", 2, 0, None),  # same task, next run, from attempt 1 again
        "t_bad2": ("PENDING", 2, 0, None),
    }
    assert _sql(app, "SELECT status, started_at, finished_at FROM jobs") == [("QUEUED", None, None)]


def test_retry_only_the_chosen_assets(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _seed(client, app)
        response = _retry(client, campaign_id, {"jobId": "job_1", "failedAssetIds": ["t_bad2"]})

    assert response.status_code == 202
    assert _tasks(app)["t_bad"][:2] == ("FAILED", 1)
    assert _tasks(app)["t_bad2"][:2] == ("PENDING", 2)


def test_an_asset_that_did_not_fail_cannot_be_retried(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _seed(client, app)
        response = _retry(client, campaign_id, {"failedAssetIds": ["t_bad", "t_ok"]})

    assert response.status_code == 409
    assert "t_ok" in response.json()["error"]["message"]
    assert _tasks(app)["t_bad"][:2] == ("FAILED", 1)
    assert _sql(app, "SELECT status FROM jobs") == [("PARTIALLY_SUCCEEDED",)]


@pytest.mark.parametrize("status", ["RUNNING", "QUEUED", "PACKAGING", "SUCCEEDED"])
def test_only_a_finished_job_with_failures_can_be_retried(app: FastAPI, status: str) -> None:
    with TestClient(app) as client:
        campaign_id = _seed(client, app, status)
        response = _retry(client, campaign_id, {"jobId": "job_1"})

    assert response.status_code == 409


def test_a_double_click_retries_once(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _seed(client, app)
        first = _retry(client, campaign_id, {"jobId": "job_1"})
        second = _retry(client, campaign_id, {"jobId": "job_1"})

    assert (first.status_code, second.status_code) == (202, 409)
    assert _tasks(app)["t_bad"][1] == 2  # not 3


def test_not_found_cases(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _seed(client, app)
        unknown_job = _retry(client, campaign_id, {"jobId": "job_x"})
        other_company = _retry(client, campaign_id, companyId=OTHER_COMPANY)
        body = {"name": "Empty", "channels": ["WEB"]}
        empty = client.post("/api/v1/campaigns", json=body, headers=_auth()).json()["campaignId"]
        no_job = _retry(client, empty)

    assert [r.status_code for r in (unknown_job, other_company, no_job)] == [404, 404, 404]


def test_a_full_queue_is_429(app: FastAPI) -> None:
    app.state.settings.max_queued_jobs_per_company = 0
    with TestClient(app) as client:
        campaign_id = _seed(client, app)
        response = _retry(client, campaign_id)

    assert response.status_code == 429
    assert _tasks(app)["t_bad"][:2] == ("FAILED", 1)


def test_a_failed_package_is_built_again_when_the_job_restarts() -> None:
    async def scenario(sessionmaker):
        async with sessionmaker() as session:
            session.add(Campaign(id="cmp_1", company_id="org_1", created_by="usr_1",
                                 name="Launch", channels=["WEB"]))  # fmt: skip
            await session.flush()
            session.add(Job(id="job_1", campaign_id="cmp_1", company_id="org_1",
                            created_by="usr_1", status="QUEUED",
                            analysis_snapshot=SUMMARY))  # fmt: skip
            await session.flush()
            session.add_all([
                Task(id="t_ok", job_id="job_1", company_id="org_1", task_type="TEXT_GENERATION",
                     channel="WEB", asset_kind="POST", status="SUCCEEDED", attempt=1, run=1),
                Task(id="t_pkg", job_id="job_1", company_id="org_1", task_type="PACKAGING",
                     status="FAILED", attempt=4, run=1, error_code="INTERNAL_ERROR"),
            ])  # fmt: skip
            await session.commit()
        async with sessionmaker() as session:
            await dispatch_service.start_queued_jobs(session, max_running=5)
        async with sessionmaker() as session:
            job = await session.get(Job, "job_1")
            packaging = (await session.scalars(select(Task).where(Task.id == "t_pkg"))).one()
            return job.status, packaging.status, packaging.run

    assert run_with_db(scenario) == ("PACKAGING", "PENDING", 2)
