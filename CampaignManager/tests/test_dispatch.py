import asyncio
from datetime import UTC, datetime, timedelta

from sqlalchemy import select

from app.background import dispatcher
from app.config import Settings
from app.db.models import Campaign, Job, Task
from app.messaging.messages import BriefSummary
from app.services import dispatch_service
from tests.utils.fakes import SUMMARY, FakeBroker
from tests.utils.messages import run_with_db

CREATED = datetime(2026, 12, 3, 10, 0, tzinfo=UTC)
PLAN = (("TEXT_GENERATION", "POST"), ("TEXT_GENERATION", "ARTICLE"), ("MEDIA_GENERATION", "IMAGE"))


def _job(job_id: str, company_id: str = "org_1", status: str = "QUEUED", minute: int = 0,
         snapshot: dict = SUMMARY) -> list:  # fmt: skip
    """A job of channel LINKEDIN with its tasks, in plan order."""
    job = Job(
        id=job_id, campaign_id="cmp_1", company_id=company_id, created_by="usr_1",
        status=status, include_media=True, brand_profile_version="brand_v3",
        guideline_versions={"LINKEDIN": "v2"}, analysis_snapshot=snapshot,
        created_at=CREATED + timedelta(minutes=minute),
    )  # fmt: skip
    tasks = [
        Task(
            id=f"{job_id}_t{index}",
            job_id=job_id,
            company_id=company_id,
            task_type=task_type,
            channel="LINKEDIN",
            asset_kind=kind,
            status="PENDING",
            attempt=0,
            run=1,
        )  # fmt: skip
        for index, (task_type, kind) in enumerate(PLAN)
    ]
    return [job, *tasks]


def _run(*rows, passes: tuple | None = None, max_running: int = 5):
    """Seed the rows, run one dispatch pass per broker; return (jobs, tasks) by id."""
    settings = Settings(max_running_jobs_per_company=max_running)

    async def scenario(sessionmaker):
        async with sessionmaker() as session:
            session.add(
                Campaign(
                    id="cmp_1",
                    company_id="org_1",
                    created_by="usr_1",
                    name="Launch",
                    channels=["LINKEDIN"],
                )  # fmt: skip
            )
            await session.flush()
            for row in rows:
                session.add_all(row)
                await session.flush()
            await session.commit()
        for broker in passes or (FakeBroker(),):
            await dispatcher.dispatch_once(sessionmaker, broker, settings)
        async with sessionmaker() as session:
            jobs = {job.id: job for job in (await session.scalars(select(Job))).all()}
            tasks = {task.id: task for task in (await session.scalars(select(Task))).all()}
            return jobs, tasks

    return run_with_db(scenario)


def test_a_queued_job_starts_and_publishes_every_task() -> None:
    broker = FakeBroker()

    jobs, tasks = _run(_job("job_1"), passes=(broker,))

    assert jobs["job_1"].status == "RUNNING"
    assert jobs["job_1"].started_at is not None
    assert {(t.status, t.attempt) for t in tasks.values()} == {("DISPATCHED", 1)}
    assert all(t.dispatched_at is not None for t in tasks.values())
    queues = [queue for queue, _ in broker.published]
    assert queues == ["campaign.generation", "campaign.generation", "campaign.media"]

    _, post = broker.published[0]
    assert post["messageType"] == "campaign.generation.requested"
    assert (post["jobId"], post["taskId"], post["companyId"]) == ("job_1", "job_1_t0", "org_1")
    assert (post["run"], post["attempt"], post["correlationId"]) == (1, 1, "job_1")
    assert post["input"] == {
        "channel": "LINKEDIN",
        "assetKind": "POST",
        "brandProfileVersion": "brand_v3",
        "guidelineVersion": "v2",
        "analysis": SUMMARY,
    }

    _, image = broker.published[2]
    assert (image["messageType"], image["taskType"]) == ("campaign.media.task", "MEDIA_GENERATION")
    assert (image["channel"], image["assetKind"], image["input"]["format"]) == (
        "LINKEDIN",
        "IMAGE",
        "png",
    )
    assert "Launch of product X" in image["input"]["prompt"]
    assert image["input"]["analysis"] == SUMMARY


def test_each_company_has_its_own_slots() -> None:
    rows = [_job(f"a{i}", "org_a", minute=i) for i in range(3)] + [_job("b0", "org_b", minute=9)]

    jobs, _ = _run(*rows, max_running=2)

    assert [jobs[f"a{i}"].status for i in range(3)] == ["RUNNING", "RUNNING", "QUEUED"]
    assert jobs["b0"].status == "RUNNING"  # never waits behind the other company


def test_running_and_packaging_jobs_hold_their_slots() -> None:
    rows = [
        _job("old_1", status="RUNNING"), _job("old_2", status="PACKAGING"),
        _job("new", minute=5),
    ]  # fmt: skip

    jobs, tasks = _run(*rows, max_running=2)

    assert jobs["new"].status == "QUEUED"
    assert tasks["new_t0"].status == "PENDING"


def test_nothing_starts_while_the_broker_is_down() -> None:
    broker = FakeBroker(ready=False)

    jobs, tasks = _run(_job("job_1"), passes=(broker,))

    assert jobs["job_1"].status == "QUEUED"
    assert {t.status for t in tasks.values()} == {"PENDING"}
    assert broker.published == []


def test_a_failed_publish_puts_the_task_back() -> None:
    failing = FakeBroker(TimeoutError())

    _, tasks = _run(_job("job_1"), passes=(failing,))

    assert len(failing.published) == 1  # stops at the first failure
    assert {(t.status, t.attempt, t.dispatched_at) for t in tasks.values()} == {
        ("PENDING", 0, None)
    }


def test_the_next_pass_sends_what_a_failed_one_left() -> None:
    working = FakeBroker()

    _, tasks = _run(_job("job_1"), passes=(FakeBroker(TimeoutError()), working))

    assert len(working.published) == 3
    assert {t.status for t in tasks.values()} == {"DISPATCHED"}


def test_a_task_already_dispatched_is_not_sent_again() -> None:
    rows = _job("job_1", status="RUNNING")
    rows[1].status = "DISPATCHED"
    broker = FakeBroker()

    _run(rows, passes=(broker,))

    assert [message["taskId"] for _, message in broker.published] == ["job_1_t1", "job_1_t2"]


def test_a_task_that_cannot_be_built_fails_instead_of_looping() -> None:
    broker = FakeBroker()

    jobs, tasks = _run(_job("job_1", snapshot={"summary": "no key messages"}), passes=(broker,))

    assert broker.published == []
    assert {(t.status, t.error_code) for t in tasks.values()} == {("FAILED", "INVALID_MESSAGE")}
    assert jobs["job_1"].status == "FAILED"  # nothing left to wait for or to package


def test_the_prompt_is_built_from_the_analysis_and_capped() -> None:
    analysis = BriefSummary.model_validate(
        {"summary": "x" * 2000, "keyMessages": ["Fast"], "tone": "Bold"}
    )

    prompt = dispatch_service.media_prompt(analysis, "INSTAGRAM")

    assert prompt.startswith("Marketing image for a Instagram campaign.")
    assert len(prompt) == 1000


def test_the_loop_wakes_up_at_once_after_a_job_is_created() -> None:
    broker = FakeBroker()
    settings = Settings(dispatch_interval_s=60)

    async def scenario(sessionmaker):
        stop, wake = asyncio.Event(), asyncio.Event()
        loop = asyncio.create_task(
            dispatcher.dispatch_loop(sessionmaker, broker, settings, stop, wake)
        )
        await asyncio.sleep(0.2)  # first pass: nothing to do, then it waits 60 s
        async with sessionmaker() as session:
            session.add(
                Campaign(
                    id="cmp_1",
                    company_id="org_1",
                    created_by="usr_1",
                    name="Launch",
                    channels=["LINKEDIN"],
                )  # fmt: skip
            )
            await session.flush()
            session.add_all(_job("job_1"))
            await session.commit()
        wake.set()
        for _ in range(50):
            if len(broker.published) == 3:
                break
            await asyncio.sleep(0.05)
        stop.set()
        await asyncio.wait_for(loop, timeout=2)

    run_with_db(scenario)

    assert len(broker.published) == 3
