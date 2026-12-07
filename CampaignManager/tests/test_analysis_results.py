from datetime import UTC, datetime, timedelta

from sqlalchemy import select

from app.db.models import Brief, Campaign
from app.messaging.consumer import ResultConsumer
from app.services import analysis_service
from tests.utils.messages import FakeIncoming, result, run_with_db

UPLOADED = datetime(2026, 12, 3, 10, 0, tzinfo=UTC)
FULL_SUMMARY = {
    "sourceLanguage": "en",
    "summary": "Launch of EcoBottle Pro.",
    "objectives": ["Drive pre-orders"],
    "targetAudience": None,
    "keyMessages": ["Cold for 36 hours"],
    "tone": "Energetic",
    "extraField": "ignored",
}
FAILURE = {
    "code": "INPUT_NOT_FOUND", "message": "The brief file could not be found.",
    "retryable": False, "retriesExhausted": False,
}  # fmt: skip


def _brief(brief_id: str, uploaded_at: datetime = UPLOADED) -> Brief:
    return Brief(
        id=brief_id, campaign_id="cmp_1", company_id="org_1", file_id=f"file_{brief_id}",
        filename="brief.pdf", content_type="application/pdf", size_bytes=10,
        analysis_status="ANALYSING", uploaded_at=uploaded_at,
    )  # fmt: skip


def _scenario(*bodies: dict, briefs: tuple[Brief, ...] | None = None):
    """Seed a campaign with its briefs, consume the bodies; return (briefs by id, campaign)."""

    async def scenario(sessionmaker):
        async with sessionmaker() as session:
            session.add(
                Campaign(
                    id="cmp_1",
                    company_id="org_1",
                    created_by="usr_1",
                    name="Launch",
                    channels=["WEB"],
                    status="BRIEF_UPLOADED",
                )  # fmt: skip
            )
            await session.flush()
            session.add_all(briefs or (_brief("brf_1"),))
            await session.commit()
        consumer = ResultConsumer(sessionmaker, {"BRIEF_ANALYSIS": analysis_service.apply_result})
        messages = [FakeIncoming(body) for body in bodies]
        for message in messages:
            await consumer.on_message(message)
        assert all(message.settled == "ack" for message in messages)
        async with sessionmaker() as session:
            stored = {brief.id: brief for brief in (await session.scalars(select(Brief))).all()}
            return stored, await session.get(Campaign, "cmp_1")

    return run_with_db(scenario)


def test_success_stores_the_summary_and_analyses_the_campaign() -> None:
    briefs, campaign = _scenario(result(output={"summary": FULL_SUMMARY}))

    brief = briefs["brf_1"]
    assert brief.analysis_status == "ANALYSED"
    assert brief.analysis_summary == {  # contract form: camelCase, no nulls, no unknown fields
        "sourceLanguage": "en",
        "summary": "Launch of EcoBottle Pro.",
        "objectives": ["Drive pre-orders"],
        "keyMessages": ["Cold for 36 hours"],
        "tone": "Energetic",
    }
    assert brief.analysed_at == datetime(2026, 12, 3, 10, 30, 15, 420000, tzinfo=UTC)
    assert campaign.status == "ANALYSED"


def test_failure_stores_the_worker_message() -> None:
    body = result(messageType="campaign.task.failed", output=None, error=FAILURE)

    briefs, campaign = _scenario(body)

    assert briefs["brf_1"].analysis_status == "FAILED"
    assert briefs["brf_1"].analysis_error == "The brief file could not be found."
    assert briefs["brf_1"].analysis_summary is None
    assert campaign.status == "ANALYSIS_FAILED"


def test_an_unusable_summary_is_a_failure() -> None:
    briefs, campaign = _scenario(result(output={"summary": {"summary": "x", "keyMessages": []}}))

    assert briefs["brf_1"].analysis_status == "FAILED"
    assert briefs["brf_1"].analysis_error == analysis_service.ANALYSIS_FAILED_MESSAGE
    assert campaign.status == "ANALYSIS_FAILED"


def test_started_changes_nothing() -> None:
    briefs, campaign = _scenario(result(messageType="campaign.task.started", output=None))

    assert briefs["brf_1"].analysis_status == "ANALYSING"
    assert campaign.status == "BRIEF_UPLOADED"


def test_a_late_result_never_overwrites_a_final_state() -> None:
    late_failure = result(
        messageId="msg_2", messageType="campaign.task.failed", output=None, error=FAILURE
    )

    briefs, campaign = _scenario(result(), late_failure)

    assert briefs["brf_1"].analysis_status == "ANALYSED"
    assert campaign.status == "ANALYSED"


def test_an_older_brief_never_moves_the_campaign() -> None:
    older, newer = _brief("brf_1"), _brief("brf_2", UPLOADED + timedelta(minutes=5))

    briefs, campaign = _scenario(result(), briefs=(older, newer))

    assert briefs["brf_1"].analysis_status == "ANALYSED"
    assert briefs["brf_2"].analysis_status == "ANALYSING"
    assert campaign.status == "BRIEF_UPLOADED"  # waits for the newer brief


def test_a_result_of_another_company_changes_nothing() -> None:
    briefs, campaign = _scenario(result(companyId="org_2"))

    assert briefs["brf_1"].analysis_status == "ANALYSING"
    assert campaign.status == "BRIEF_UPLOADED"


def test_a_result_for_an_unknown_brief_is_dropped() -> None:
    briefs, campaign = _scenario(result(taskId="brf_gone", jobId="brf_gone"))

    assert briefs["brf_1"].analysis_status == "ANALYSING"
    assert campaign.status == "BRIEF_UPLOADED"
