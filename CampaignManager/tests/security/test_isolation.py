"""Tenant isolation (BR1, E5, E6): company B never sees or changes the data of company A,
and a platform_admin token cannot use the campaign routes."""

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy import func, select

from app.config import Settings
from app.core.security import PLATFORM_COMPANY_ID
from app.db.models import Brief, Campaign, Job, Task
from app.main import create_app
from tests.utils.platform import BRIEF, Platform
from tests.utils.tokens import generate_keypair

PRIVATE, PUBLIC = generate_keypair()
COMPANY_B = {"companyId": "b2222222-2222-4222-8222-222222222222",
             "userId": "u2222222-2222-4222-8222-222222222222"}  # fmt: skip
ADMIN = {"role": "platform_admin", "companyId": PLATFORM_COMPANY_ID}


def _routes(campaign_id: str, job_id: str) -> list[tuple[str, str, dict]]:
    """Every public route, called on a campaign and job of company A."""
    return [
        ("GET", f"/campaigns/{campaign_id}", {}),
        ("POST", f"/campaigns/{campaign_id}/brief", {"files": {"file": BRIEF}}),
        ("GET", f"/campaigns/{campaign_id}/analysis", {}),
        ("POST", f"/campaigns/{campaign_id}/generate", {"json": {"includeMedia": True}}),
        ("GET", f"/campaigns/{campaign_id}/jobs", {}),
        ("GET", f"/campaigns/{campaign_id}/jobs/{job_id}", {}),
        ("POST", f"/campaigns/{campaign_id}/retry", {"json": {"jobId": job_id}}),
        ("GET", f"/campaigns/{campaign_id}/package", {}),
        ("GET", f"/campaigns/{campaign_id}/package?jobId={job_id}", {}),
    ]


@pytest.fixture
def app() -> FastAPI:
    return create_app(Settings(jwt_public_key=PUBLIC, jwt_public_key_path=None))


def _snapshot(platform: Platform) -> dict:
    """Row counts and statuses of company A, to prove nothing changed."""

    async def read():
        async with platform.app.state.sessionmaker() as session:
            counts = {
                model.__name__: await session.scalar(select(func.count()).select_from(model))
                for model in (Campaign, Brief, Job, Task)
            }
            statuses = (await session.execute(select(Job.id, Job.status))).all()
            return counts, sorted(statuses)

    return platform.client.portal.call(read)


def test_the_table_covers_every_public_route(app: FastAPI) -> None:
    public = {
        (method.upper(), path.removeprefix("/api/v1"))
        for path, operations in app.openapi()["paths"].items()
        if path.startswith("/api/v1")
        for method in operations
    }
    routes = _routes("{campaign_id}", "{job_id}")
    tested = {(method, path.split("?")[0]) for method, path, _ in routes}
    tested |= {("GET", "/campaigns"), ("POST", "/campaigns")}  # no resource id: tested below

    assert public == tested


def test_another_company_gets_404_on_every_route(app: FastAPI) -> None:
    with TestClient(app) as client:
        platform = Platform(app, client, PRIVATE)
        campaign_id = platform.analysed_campaign(["WEB"])
        job_id = platform.finished_job(campaign_id)
        before = _snapshot(platform)
        sent_before = len(platform.broker.published)

        answers = {
            (method, path): platform.call(method, path, COMPANY_B, **kwargs)
            for method, path, kwargs in _routes(campaign_id, job_id)
        }
        listed = platform.call("GET", "/campaigns", COMPANY_B).json()

        after = _snapshot(platform)
        sent_after = len(platform.broker.published)

    for route, response in answers.items():
        assert response.status_code == 404, route
        assert response.json()["error"]["code"] == "RESOURCE_NOT_FOUND", route
        assert campaign_id not in response.text, route  # the 404 does not confirm it exists
    assert (listed["items"], listed["total"]) == ([], 0)
    assert after == before  # nothing created or changed for company A
    assert sent_after == sent_before  # nothing published
    assert len(platform.files.briefs) == 1 and len(platform.files.links) == 0


def test_a_job_of_another_company_is_not_found_from_its_own_campaign(app: FastAPI) -> None:
    with TestClient(app) as client:
        platform = Platform(app, client, PRIVATE)
        job_a = platform.finished_job(platform.analysed_campaign(["WEB"]))
        campaign_b = platform.analysed_campaign(["WEB"], COMPANY_B)
        answers = [
            platform.call("GET", f"/campaigns/{campaign_b}/jobs/{job_a}", COMPANY_B),
            platform.call("GET", f"/campaigns/{campaign_b}/package?jobId={job_a}", COMPANY_B),
            platform.call(
                "POST", f"/campaigns/{campaign_b}/retry", COMPANY_B, json={"jobId": job_a}
            ),  # fmt: skip
        ]

    assert [r.status_code for r in answers] == [404, 404, 404]
    assert platform.files.links == []


def test_a_platform_admin_cannot_use_the_campaign_routes(app: FastAPI) -> None:
    with TestClient(app) as client:
        platform = Platform(app, client, PRIVATE)
        campaign_id = platform.analysed_campaign(["WEB"])
        job_id = platform.finished_job(campaign_id)
        routes = [
            ("GET", "/campaigns", {}),
            ("POST", "/campaigns", {"json": {"name": "Admin", "channels": ["WEB"]}}),
            *_routes(campaign_id, job_id),
        ]
        answers = {
            (method, path): platform.call(method, path, ADMIN, **kwargs)
            for method, path, kwargs in routes
        }

    for route, response in answers.items():
        assert response.status_code == 403, route
        assert response.json()["error"]["code"] == "INSUFFICIENT_ROLE", route


def test_a_result_for_another_company_does_not_touch_the_task(app: FastAPI) -> None:
    with TestClient(app) as client:
        platform = Platform(app, client, PRIVATE)
        campaign_id = platform.analysed_campaign(["WEB"])
        platform.call("POST", f"/campaigns/{campaign_id}/generate", json={"includeMedia": False})
        request = platform.dispatch()[0][1]
        # A worker answers with the right task id but the company of someone else
        platform.answer({**request, "companyId": COMPANY_B["companyId"]},
                        assets=[platform.asset(request)])  # fmt: skip
        job = platform.call("GET", f"/campaigns/{campaign_id}/jobs/{request['jobId']}").json()

    task = next(t for t in job["tasks"] if t["taskId"] == request["taskId"])
    assert task["status"] == "DISPATCHED"
    assert job["progress"]["succeeded"] == 0
