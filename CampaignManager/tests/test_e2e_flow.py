"""End-to-end flow (E1): campaign, brief, analysis, generation, packaging and download link,
through the HTTP API and the result consumer, with the broker and the other services faked."""

from collections import Counter

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient

from app.config import Settings
from app.main import create_app
from tests.utils.fakes import SUMMARY
from tests.utils.platform import BRIEF, Platform
from tests.utils.tokens import COMPANY_ID, USER_ID, generate_keypair

PRIVATE, PUBLIC = generate_keypair()
TIMEOUT = {"code": "PROVIDER_TIMEOUT", "message": "The model did not answer.",
           "retryable": True, "retriesExhausted": True}  # fmt: skip


@pytest.fixture
def app() -> FastAPI:
    return create_app(Settings(jwt_public_key=PUBLIC, jwt_public_key_path=None))


def test_a_campaign_goes_from_brief_to_download_link(app: FastAPI) -> None:
    with TestClient(app) as client:
        platform = Platform(app, client, PRIVATE)

        # 1. Campaign and brief
        body = {"name": "Spring launch", "channels": ["LINKEDIN", "WEB"]}
        created = platform.call("POST", "/campaigns", json=body)
        assert created.status_code == 201
        campaign_id = created.json()["campaignId"]
        uploaded = platform.call("POST", f"/campaigns/{campaign_id}/brief", files={"file": BRIEF})
        assert uploaded.status_code == 202
        assert uploaded.json()["analysisStatus"] == "ANALYSING"
        assert platform.files.briefs[0]["company_id"] == COMPANY_ID

        # 2. The Analysis Worker answers
        [(queue, analysis)] = platform.published()
        assert (queue, analysis["companyId"]) == ("campaign.analysis", COMPANY_ID)
        platform.answer(analysis, output={"summary": SUMMARY})
        state = platform.call("GET", f"/campaigns/{campaign_id}/analysis").json()
        assert (state["status"], state["summary"]) == ("ANALYSED", SUMMARY)
        assert platform.call("GET", f"/campaigns/{campaign_id}").json()["status"] == "ANALYSED"

        # 3. Generation: one task per asset of each channel
        accepted = platform.call("POST", f"/campaigns/{campaign_id}/generate",
                                 json={"includeMedia": True})  # fmt: skip
        assert accepted.status_code == 202
        job_url = accepted.json()["statusUrl"].removeprefix("/api/v1")
        assert platform.call("GET", job_url).json()["status"] == "QUEUED"

        tasks = platform.dispatch()
        assert Counter(queue for queue, _ in tasks) == {"campaign.generation": 4,
                                                        "campaign.media": 2}  # fmt: skip
        assert all(body["input"]["analysis"] == SUMMARY for _, body in tasks)
        assert platform.call("GET", job_url).json()["status"] == "RUNNING"

        # 4. The workers answer every task
        for _, request in tasks:
            platform.answer(request, "started")
            platform.answer(request, assets=[platform.asset(request)])
        job = platform.call("GET", job_url).json()
        assert job["status"] == "PACKAGING"
        assert job["progress"] == {"total": 6, "succeeded": 6, "failed": 0, "pending": 0}

        # 5. Packaging
        [(queue, package)] = platform.dispatch()
        assert queue == "campaign.package"
        assert len(package["input"]["assets"]) == 6
        result = platform.answer(package, assets=[platform.asset(package)])
        platform.deliver(result)  # a redelivered result changes nothing
        assert platform.call("GET", job_url).json()["status"] == "SUCCEEDED"

        # 6. Download link of the package
        link = platform.call("GET", f"/campaigns/{campaign_id}/package")
        assert platform.dispatch() == []  # nothing left to send

    assert link.status_code == 200
    body = link.json()
    package_file = result["assets"][0]["fileId"]
    assert body["jobStatus"] == "SUCCEEDED"
    assert body["url"] == f"/api/v1/files/{package_file}/download?token=t"
    assert [item["status"] for item in body["manifest"]] == ["SUCCEEDED"] * 6
    assert platform.files.links == [
        {"file_id": package_file, "company_id": COMPANY_ID, "user_id": USER_ID}
    ]


def test_a_failed_asset_is_retried_and_the_job_completes(app: FastAPI) -> None:
    with TestClient(app) as client:
        platform = Platform(app, client, PRIVATE)
        campaign_id = platform.analysed_campaign(["WEB"])
        job_id = platform.call("POST", f"/campaigns/{campaign_id}/generate",
                               json={"includeMedia": True}).json()["jobId"]  # fmt: skip
        job_url = f"/campaigns/{campaign_id}/jobs/{job_id}"

        # The image fails for good, the texts succeed: packaged without it
        tasks = platform.dispatch()
        for _, request in tasks:
            if request["taskType"] == "MEDIA_GENERATION":
                image = request
                platform.answer(request, "failed", error=TIMEOUT)
            else:
                platform.answer(request, assets=[platform.asset(request)])
        [(_, package)] = platform.dispatch()
        failed_items = [a for a in package["input"]["assets"] if a["status"] == "FAILED"]
        assert [a["taskId"] for a in failed_items] == [image["taskId"]]
        platform.answer(package, assets=[platform.asset(package)])
        partial = platform.call("GET", f"/campaigns/{campaign_id}/package").json()
        assert partial["jobStatus"] == "PARTIALLY_SUCCEEDED"
        assert {i["taskId"]: i["errorCode"] for i in partial["manifest"]}[image["taskId"]] == (
            "PROVIDER_TIMEOUT"
        )
        assert platform.files.deleted == [(image["taskId"], 1)]  # its files are compensated

        # Retry: only the failed image goes out again, as run 2
        retried = platform.call("POST", f"/campaigns/{campaign_id}/retry", json={})
        assert retried.status_code == 202
        assert retried.json()["status"] == "QUEUED"
        [(queue, again)] = platform.dispatch()
        assert (queue, again["taskId"], again["run"]) == ("campaign.media", image["taskId"], 2)
        platform.answer(image, assets=[platform.asset(image)])  # late run 1: ignored
        assert platform.call("GET", job_url).json()["status"] == "RUNNING"
        platform.answer(again, assets=[platform.asset(again)])

        [(_, repackage)] = platform.dispatch()
        assert repackage["run"] == 2
        assert all(a["status"] == "SUCCEEDED" for a in repackage["input"]["assets"])
        final = platform.answer(repackage, assets=[platform.asset(repackage)])
        job = platform.call("GET", job_url).json()
        link = platform.call("GET", f"/campaigns/{campaign_id}/package").json()

    assert job["status"] == "SUCCEEDED"
    assert job["progress"] == {"total": 3, "succeeded": 3, "failed": 0, "pending": 0}
    assert link["url"] == f"/api/v1/files/{final['assets'][0]['fileId']}/download?token=t"
