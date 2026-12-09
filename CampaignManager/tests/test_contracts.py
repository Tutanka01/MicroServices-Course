"""The messages this service publishes, checked against the JSON Schemas of their consumer.

tests/contracts/ holds copies of campaign-generation-worker/contracts/*.schema.json (main).
When a schema changes there, copy it again: these tests then show what has to follow.
"""

import json
from pathlib import Path

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from jsonschema import Draft202012Validator

from app.config import Settings
from app.main import create_app
from tests.utils.platform import Platform
from tests.utils.tokens import generate_keypair

PRIVATE, PUBLIC = generate_keypair()
CONTRACTS = Path(__file__).parent / "contracts"
SCHEMAS = {
    "campaign.generation": "campaign.generation.requested.schema.json",
    "campaign.package": "campaign.package.requested.schema.json",
}
TIMEOUT = {"code": "AI_PROVIDER_TIMEOUT", "message": "The provider did not answer.",
           "retryable": True, "retriesExhausted": True}  # fmt: skip


def _validator(queue: str) -> Draft202012Validator:
    schema = json.loads((CONTRACTS / SCHEMAS[queue]).read_text(encoding="utf-8"))
    return Draft202012Validator(schema)


def _errors(queue: str, body: dict) -> list[str]:
    return [error.message for error in _validator(queue).iter_errors(body)]


@pytest.fixture
def app() -> FastAPI:
    return create_app(Settings(jwt_public_key=PUBLIC, jwt_public_key_path=None))


def test_the_copied_schemas_are_valid() -> None:
    for name in SCHEMAS.values():
        Draft202012Validator.check_schema(json.loads((CONTRACTS / name).read_text("utf-8")))


@pytest.mark.parametrize("media_fails", [False, True])
def test_text_and_package_requests_follow_the_generation_worker_schemas(
    app: FastAPI, media_fails: bool
) -> None:
    with TestClient(app) as client:
        platform = Platform(app, client, PRIVATE)
        campaign_id = platform.analysed_campaign(["LINKEDIN", "WEB"])
        platform.call("POST", f"/campaigns/{campaign_id}/generate", json={"includeMedia": True})
        tasks = platform.dispatch()
        for _, request in tasks:
            if media_fails and request["taskType"] == "MEDIA_GENERATION":
                platform.answer(request, "failed", error=TIMEOUT)
            else:
                platform.answer(request, assets=[platform.asset(request)])
        [(_, package)] = platform.dispatch()

    texts = [body for queue, body in tasks if queue == "campaign.generation"]
    assert len(texts) == 4
    for body in texts:
        assert _errors("campaign.generation", body) == []
    assert _errors("campaign.package", package) == []
    delivered = [a for a in package["input"]["assets"] if a["status"] == "SUCCEEDED"]
    assert len(delivered) == (4 if media_fails else 6)
    assert all(a["contentType"] and a["sizeBytes"] >= 1 for a in delivered)


def test_the_package_schema_rejects_a_delivered_asset_without_its_details() -> None:
    """Guards the test above: the bug found in review (fileId alone) must not validate."""
    asset = {"taskId": "t_1", "taskType": "TEXT_GENERATION", "channel": "WEB",
             "assetKind": "POST", "status": "SUCCEEDED", "guidelineVersion": "v1",
             "fileId": "fil_1"}  # fmt: skip
    body = {
        "messageId": "msg_1", "messageType": "campaign.package.requested",
        "schemaVersion": "1.0", "jobId": "job_1", "taskId": "t_pkg", "campaignId": "cmp_1",
        "companyId": "org_1", "taskType": "PACKAGING", "run": 1, "attempt": 1,
        "correlationId": "job_1",
        "input": {"campaignName": "Launch", "brandProfileVersion": "v3", "assets": [asset]},
    }  # fmt: skip

    assert _errors("campaign.package", body) != []
