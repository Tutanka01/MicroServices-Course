import asyncio
from datetime import timedelta

import pytest
from fastapi.testclient import TestClient
from sqlalchemy import select

from app.background import watchdog
from app.config import Settings
from app.db.models import Brief, Campaign, Job, Task, utcnow
from app.main import create_app
from app.services import analysis_service
from tests.utils.messages import run_with_db

NOW = utcnow()
SETTINGS = Settings(text_task_timeout_s=960, image_task_timeout_s=600, queue_timeout_s=3600)


def _ago(seconds: int):
    return NOW - timedelta(seconds=seconds)


def _task(task_id: str, task_type: str = "TEXT_GENERATION", status: str = "DISPATCHED",
          idle_s: int = 0, dispatched_s: int | None = None) -> Task:  # fmt: skip
    return Task(id=task_id, job_id="job_1", company_id="org_1", task_type=task_type,
                channel="WEB", asset_kind="POST", status=status, attempt=1, run=1,
                last_update_at=_ago(idle_s),
                dispatched_at=None if dispatched_s is None else _ago(dispatched_s))  # fmt: skip


def _brief(brief_id: str, status: str = "ANALYSING", age_s: int = 0) -> Brief:
    return Brief(id=brief_id, campaign_id="cmp_1", company_id="org_1", file_id="fil_1",
                 filename="b.pdf", content_type="application/pdf", size_bytes=10,
                 analysis_status=status, uploaded_at=_ago(age_s))  # fmt: skip


def _expire(*rows, campaign_status: str = "ANALYSED"):
    """Seed a RUNNING job (and briefs) with the rows, run one check at NOW.

    Returns (expired, tasks by id, job, briefs by id, campaign).
    """

    async def scenario(sessionmaker):
        async with sessionmaker() as session:
            campaign = Campaign(
                id="cmp_1", company_id="org_1", created_by="usr_1", name="Launch",
                channels=["WEB"], status=campaign_status,
            )  # fmt: skip
            session.add(campaign)
            await session.flush()
            session.add(Job(id="job_1", campaign_id="cmp_1", company_id="org_1",
                            created_by="usr_1", status="RUNNING"))  # fmt: skip
            await session.flush()
            session.add_all(rows)
            await session.commit()
        async with sessionmaker() as session:
            expired = await watchdog.expire(session, SETTINGS, NOW)
        async with sessionmaker() as session:
            tasks = {t.id: t for t in (await session.scalars(select(Task))).all()}
            briefs = {b.id: b for b in (await session.scalars(select(Brief))).all()}
            job = await session.get(Job, "job_1")
            return expired, tasks, job, briefs, await session.get(Campaign, "cmp_1")

    return run_with_db(scenario)


def test_a_silent_text_task_fails_after_its_timeout() -> None:
    expired, tasks, _, _, _ = _expire(
        _task("t_old", idle_s=961), _task("t_busy", idle_s=900), _task("t_other", idle_s=0)
    )

    assert expired["tasks"] == ["t_old"]
    old = tasks["t_old"]
    assert (old.status, old.error_code) == ("FAILED", "TASK_TIMEOUT")
    assert old.error_message == "The asset took too long to generate."
    assert old.finished_at is not None
    assert tasks["t_busy"].status == "DISPATCHED"


def test_each_task_type_has_its_own_timeout() -> None:
    expired, tasks, _, _, _ = _expire(
        _task("t_img", "MEDIA_GENERATION", idle_s=700), _task("t_text", idle_s=700),
        _task("t_pkg", "PACKAGING", idle_s=1000),
    )  # fmt: skip

    assert sorted(expired["tasks"]) == ["t_img", "t_pkg"]
    assert tasks["t_text"].status == "DISPATCHED"


def test_the_time_in_the_queue_is_not_part_of_the_attempt() -> None:
    expired, tasks, _, _, _ = _expire(
        _task("t_waiting", idle_s=3000, dispatched_s=3000),  # no worker started it yet
        _task("t_running", idle_s=100, dispatched_s=5000),  # long wait, then started
        _task("t_stuck", idle_s=1000, dispatched_s=1500),  # started, then silent
        _task("t_lost", idle_s=3601, dispatched_s=3601),  # its message never came
        _task("t_lost_img", "MEDIA_GENERATION", idle_s=3601, dispatched_s=3601),
    )

    assert sorted(expired["tasks"]) == ["t_lost", "t_lost_img", "t_stuck"]
    assert tasks["t_waiting"].status == tasks["t_running"].status == "DISPATCHED"


def test_only_dispatched_tasks_can_time_out() -> None:
    expired, tasks, _, _, _ = _expire(
        _task("t_pending", status="PENDING", idle_s=5000),
        _task("t_done", status="SUCCEEDED", idle_s=5000),
    )

    assert expired["tasks"] == []
    assert tasks["t_done"].status == "SUCCEEDED"


def test_the_job_moves_on_when_its_last_asset_times_out() -> None:
    _, _, job, _, _ = _expire(
        _task("t_ok", status="SUCCEEDED", idle_s=2000), _task("t_late", idle_s=2000)
    )

    assert job.status == "PACKAGING"  # packaged with the timed-out asset marked failed


def test_a_job_whose_assets_all_time_out_fails() -> None:
    _, _, job, _, _ = _expire(_task("t_1", idle_s=2000), _task("t_2", idle_s=2000))

    assert job.status == "FAILED"


def test_a_stuck_analysis_fails_and_the_campaign_can_get_a_new_brief() -> None:
    expired, _, _, briefs, campaign = _expire(
        _brief("brf_old", age_s=3601), campaign_status="BRIEF_UPLOADED"
    )

    assert expired["analyses"] == ["brf_old"]
    assert briefs["brf_old"].analysis_status == "FAILED"
    assert briefs["brf_old"].analysis_error == analysis_service.ANALYSIS_TIMEOUT_MESSAGE
    assert campaign.status == "ANALYSIS_FAILED"


def test_recent_or_finished_analyses_are_left_alone() -> None:
    expired, _, _, briefs, _ = _expire(
        _brief("brf_new", age_s=3000), _brief("brf_done", "ANALYSED", age_s=5000)
    )

    assert expired["analyses"] == []
    assert briefs["brf_new"].analysis_status == "ANALYSING"
    assert briefs["brf_done"].analysis_status == "ANALYSED"


def test_the_loop_checks_every_interval_until_stopped(monkeypatch: pytest.MonkeyPatch) -> None:
    calls = []

    async def fake_expire(session, settings, now=None):
        calls.append(1)
        if len(calls) == 1:
            raise RuntimeError("database is locked")  # a failed check does not stop the loop
        return {"tasks": [], "analyses": []}

    monkeypatch.setattr(watchdog, "expire", fake_expire)

    async def scenario(sessionmaker):
        stop = asyncio.Event()
        task = asyncio.create_task(
            watchdog.watchdog_loop(sessionmaker, Settings(watchdog_interval_s=1), stop)
        )
        await asyncio.sleep(2.5)
        stop.set()
        await asyncio.wait_for(task, timeout=2)

    run_with_db(scenario)

    assert len(calls) == 2


def test_the_app_starts_and_stops_the_watchdog() -> None:
    app = create_app()
    with TestClient(app):
        task = app.state.watchdog_task
        assert not task.done()

    assert task.done()
    assert task.exception() is None
