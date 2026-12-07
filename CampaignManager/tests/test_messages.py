import json

import pytest
from pydantic import ValidationError

from app.messaging.messages import (
    MAX_PACKAGE_ASSETS,
    AnalysisInput,
    AnalysisRequested,
    BriefSummary,
    GenerationInput,
    GenerationRequested,
    InvalidMessageError,
    MediaInput,
    MediaRequested,
    PackageAsset,
    PackageInput,
    PackageRequested,
    parse_result,
)

HEADER = {
    "job_id": "job_1",
    "task_id": "tsk_1",
    "campaign_id": "cmp_1",
    "company_id": "org_1",
    "run": 1,
    "attempt": 1,
    "correlation_id": "corr:cmp_1:job_1",
}
SUMMARY = {
    "sourceLanguage": "en",
    "summary": "Launch of EcoBottle Pro.",
    "objectives": ["Drive pre-orders"],
    "keyMessages": ["Keeps water cold for 36 hours"],
    "tone": "Energetic",
}
RESULT = {
    "messageId": "msg_r1",
    "messageType": "campaign.task.succeeded",
    "schemaVersion": "1.1",
    "jobId": "job_1",
    "taskId": "tsk_1",
    "campaignId": "cmp_1",
    "companyId": "org_1",
    "taskType": "BRIEF_ANALYSIS",
    "run": 1,
    "attempt": 1,
    "correlationId": "corr:cmp_1:job_1",
    "occurredAt": "2026-12-03T10:30:15.420Z",
    "output": {"summary": SUMMARY},
    "error": None,
}
FAILURE = {"code": "AI_PROVIDER_TIMEOUT", "message": "The AI provider timed out."}


def _body(message) -> dict:
    return json.loads(message.to_body())


def _result(**changes) -> bytes:
    return json.dumps({**RESULT, **changes}).encode()


def test_analysis_request_uses_the_contract_field_names() -> None:
    body = _body(AnalysisRequested(**HEADER, input=AnalysisInput(brief_file_id="fil_1")))

    assert body["messageType"] == "campaign.analysis.requested"
    assert body["taskType"] == "BRIEF_ANALYSIS"
    assert body["schemaVersion"] == "1.0"
    assert body["messageId"].startswith("msg_")
    assert body["input"] == {"briefFileId": "fil_1"}
    assert {"jobId", "taskId", "campaignId", "companyId", "correlationId"} <= body.keys()


def test_every_message_gets_its_own_id() -> None:
    first, second = (
        AnalysisRequested(**HEADER, input=AnalysisInput(brief_file_id="fil_1")) for _ in range(2)
    )

    assert first.message_id != second.message_id


def test_generation_request_carries_the_frozen_analysis() -> None:
    message = GenerationRequested(
        **HEADER,
        input=GenerationInput(
            channel="WEB",
            asset_kind="BLOG_ARTICLE",
            brand_profile_version="brand_v3",
            guideline_version="v1",
            analysis=BriefSummary.model_validate(SUMMARY),
        ),
    )

    body = _body(message)

    assert body["taskType"] == "TEXT_GENERATION"
    assert body["input"]["assetKind"] == "BLOG_ARTICLE"
    assert body["input"]["analysis"] == SUMMARY  # unchanged, and no null fields
    assert "briefFileId" not in body["input"]


# Required by validate_media_task in MediaGeneration/src/models/messages.py (Laila, PR #33)
MEDIA_TASK_REQUIRED = {
    "messageId", "messageType", "schemaVersion", "jobId", "taskId", "campaignId", "companyId",
    "attempt", "correlationId", "run", "channel", "assetKind", "input", "taskType",
}  # fmt: skip


def test_media_task_has_what_the_media_worker_validates() -> None:
    media_input = MediaInput(prompt="A bright product photo", brand_profile_version="brand_v3",
                             guideline_version="v1", analysis=BriefSummary(**SUMMARY))  # fmt: skip
    body = json.loads(MediaRequested(**HEADER, channel="WEB", input=media_input).to_body())

    # exactly these keys at the top level
    assert body.keys() == MEDIA_TASK_REQUIRED
    assert (body["messageType"], body["taskType"]) == ("campaign.media.task", "MEDIA_GENERATION")
    assert (body["channel"], body["assetKind"], body["attempt"]) == ("WEB", "IMAGE", 1)
    assert body["input"] == {
        "prompt": "A bright product photo",
        "format": "png",
        "brandProfileVersion": "brand_v3",
        "guidelineVersion": "v1",
        "analysis": SUMMARY,
    }


@pytest.mark.parametrize(
    "change",
    [{"attempt": 5}, {"run": 0}, {"company_id": "org 1"}, {"correlation_id": "a" * 129}],
)
def test_invalid_envelope_values_are_rejected(change: dict) -> None:
    with pytest.raises(ValidationError):
        AnalysisRequested(**{**HEADER, **change}, input=AnalysisInput(brief_file_id="fil_1"))


def test_a_summary_needs_key_messages() -> None:
    with pytest.raises(ValidationError):
        BriefSummary.model_validate({"summary": "x", "keyMessages": []})


def test_package_request_lists_failed_assets_with_their_error() -> None:
    failed = PackageAsset(
        task_id="tsk_2", task_type="MEDIA_GENERATION", channel="INSTAGRAM", asset_kind="IMAGE",
        status="FAILED", guideline_version="v1", error=FAILURE,
    )  # fmt: skip
    message = PackageRequested(
        **HEADER,
        input=PackageInput(
            campaign_name="Launch", brand_profile_version="brand_v3", assets=[failed]
        ),
    )

    asset = _body(message)["input"]["assets"][0]

    assert _body(message)["taskType"] == "PACKAGING"
    assert asset["error"] == FAILURE
    assert "fileId" not in asset


@pytest.mark.parametrize(
    "details",
    [
        {"status": "SUCCEEDED", "file_id": "fil_2", "content_type": "text/markdown"},
        {"status": "SUCCEEDED", "file_id": "fil_2", "size_bytes": 812},
        {"status": "FAILED"},
    ],
)
def test_a_package_asset_needs_the_details_of_its_status(details: dict) -> None:
    with pytest.raises(ValidationError):
        PackageAsset(task_id="tsk_2", task_type="TEXT_GENERATION", channel="WEB",
                     asset_kind="POST", guideline_version="v1", **details)  # fmt: skip


def test_package_request_is_limited_to_50_assets() -> None:
    asset = PackageAsset(
        task_id="tsk_2", task_type="TEXT_GENERATION", channel="WEB", asset_kind="POST",
        status="SUCCEEDED", guideline_version="v1", file_id="fil_2",
        content_type="text/markdown", size_bytes=812,
    )  # fmt: skip
    with pytest.raises(ValidationError):
        PackageInput(
            campaign_name="Launch",
            brand_profile_version="brand_v3",
            assets=[asset] * (MAX_PACKAGE_ASSETS + 1),
        )


def test_parses_the_analysis_result() -> None:
    event = parse_result(_result())

    assert event.message_type == "campaign.task.succeeded"
    assert event.task_type == "BRIEF_ANALYSIS"
    assert BriefSummary.model_validate(event.output["summary"]).key_messages == [
        "Keeps water cold for 36 hours"
    ]


def test_accepts_any_1x_version_and_ignores_unknown_fields() -> None:
    event = parse_result(_result(schemaVersion="1.7", newField={"a": 1}))

    assert event.schema_version == "1.7"
    assert not hasattr(event, "new_field")


def test_rejects_another_major_version() -> None:
    with pytest.raises(InvalidMessageError, match="schemaVersion"):
        parse_result(_result(schemaVersion="2.0"))


def test_parses_a_failure_with_its_error() -> None:
    error = {**FAILURE, "retryable": True, "retriesExhausted": True}
    event = parse_result(_result(messageType="campaign.task.failed", output=None, error=error))

    assert event.error.code == "AI_PROVIDER_TIMEOUT"
    assert event.error.retries_exhausted


def test_parses_a_generation_result_with_assets() -> None:
    asset = {"fileId": "fil_9", "kind": "POST", "contentType": "text/markdown", "sizeBytes": 812}
    event = parse_result(_result(taskType="TEXT_GENERATION", output=None, assets=[asset]))

    assert event.assets[0].file_id == "fil_9"


@pytest.mark.parametrize(
    "changes",
    [
        {"messageType": "campaign.task.failed"},  # failure without error
        {"error": FAILURE},  # success with an error
        {"messageType": "campaign.task.unknown"},
        {"attempt": 0},
    ],
)
def test_inconsistent_results_are_rejected(changes: dict) -> None:
    with pytest.raises(InvalidMessageError):
        parse_result(_result(**changes))


def test_the_error_never_repeats_the_body() -> None:
    with pytest.raises(InvalidMessageError) as raised:
        parse_result(_result(companyId="org 1 <script>"))

    assert "script" not in str(raised.value)
    assert "companyId" in str(raised.value)


def test_not_json_is_rejected() -> None:
    with pytest.raises(InvalidMessageError):
        parse_result(b"\xff not json")
