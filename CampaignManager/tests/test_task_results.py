import asyncio
from datetime import timedelta

import pytest
from sqlalchemy import select

from app.core.errors import NotFoundError, ServiceUnavailableError
from app.db.models import Campaign, Job, Task, utcnow
from app.messaging.consumer import ResultConsumer
from app.services import task_service
from app.services.task_service import TASK_TYPES, TaskResults
from tests.utils.messages import FakeIncoming, result, run_with_db

ASSET = {"fileId": "fil_out", "kind": "POST", "contentType": "text/markdown", "sizeBytes": 812}
FAILURE = {
    "code": "AI_PROVIDER_TIMEOUT", "message": "The AI provider timed out.",
    "retryable": True, "retriesExhausted": True,
}  # fmt: skip


class FakeFiles:
    """Records delete_task_files calls; raises the queued errors first."""

    def __init__(self, *errors: Exception) -> None:
        self.errors = list(errors)
        self.deletes: list[tuple[str, str, int]] = []

    async def delete_task_files(self, *, company_id: str, task_id: str, run: int) -> int:
        self.deletes.append((company_id, task_id, run))
        if self.errors:
            raise self.errors.pop(0)
        return 1


def _event(task_id: str = "t_text", **changes) -> dict:
    task_type = "MEDIA_GENERATION" if task_id == "t_img" else "TEXT_GENERATION"
    base = {
        "messageId": f"msg_{changes.get('messageType', 'succeeded').split('.')[-1]}_{task_id}",
        "jobId": "job_1", "taskId": task_id, "taskType": task_type,
        "output": None, "assets": [ASSET],
    }  # fmt: skip
    return result(**{**base, **changes})


def _started(attempt: int, task_id: str = "t_text") -> dict:
    return _event(
        task_id, messageId=f"msg_started_{attempt}", messageType="campaign.task.started",
        attempt=attempt, assets=[],
    )  # fmt: skip


def _failed(task_id: str = "t_text", **changes) -> dict:
    return _event(task_id, messageType="campaign.task.failed", assets=[], error=FAILURE, **changes)


def _task(task_id: str, task_type: str, **columns) -> Task:
    values = {"status": "DISPATCHED", "attempt": 1, "run": 1, **columns}
    return Task(id=task_id, job_id="job_1", company_id="org_1", task_type=task_type,
                channel="LINKEDIN", asset_kind="POST", **values)  # fmt: skip


def _run(*bodies: dict, files: FakeFiles | None = None, text: dict | None = None):
    """Seed one RUNNING job with a text and a media task, consume the bodies.

    Returns (tasks by id, job, files fake).
    """
    files = files or FakeFiles()

    async def scenario(sessionmaker):
        async with sessionmaker() as session:
            session.add(Campaign(id="cmp_1", company_id="org_1", created_by="usr_1",
                                 name="Launch", channels=["LINKEDIN"]))  # fmt: skip
            await session.flush()
            session.add(Job(id="job_1", campaign_id="cmp_1", company_id="org_1",
                            created_by="usr_1", status="RUNNING"))  # fmt: skip
            await session.flush()
            session.add_all([
                _task("t_text", "TEXT_GENERATION", **(text or {})),
                _task("t_img", "MEDIA_GENERATION"),
            ])  # fmt: skip
            await session.commit()
        handlers = dict.fromkeys(TASK_TYPES, TaskResults(files).apply)
        consumer = ResultConsumer(sessionmaker, handlers)
        for body in bodies:
            message = FakeIncoming(body)
            await consumer.on_message(message)
            assert message.settled == "ack"
        async with sessionmaker() as session:
            tasks = {task.id: task for task in (await session.scalars(select(Task))).all()}
            return tasks, await session.get(Job, "job_1"), files

    return run_with_db(scenario)


def test_success_records_the_output_and_the_first_asset() -> None:
    tasks, job, files = _run(_event(), _event("t_img", assets=[{**ASSET, "kind": "IMAGE"}]))

    text = tasks["t_text"]
    assert text.status == "SUCCEEDED"
    assert text.output_files == [ASSET]
    assert text.finished_at is not None
    assert tasks["t_img"].status == "SUCCEEDED"
    assert job.first_asset_at is not None
    assert files.deletes == []


def test_failure_keeps_the_worker_error_and_compensates() -> None:
    tasks, _, files = _run(_failed(attempt=4))

    text = tasks["t_text"]
    assert (text.status, text.error_code) == ("FAILED", "AI_PROVIDER_TIMEOUT")
    assert text.error_message == "The AI provider timed out."
    assert text.attempt == 4
    assert files.deletes == [("org_1", "t_text", 1)]


def test_a_success_without_files_is_a_failure() -> None:
    tasks, _, files = _run(_event(assets=[]))

    assert (tasks["t_text"].status, tasks["t_text"].error_code) == ("FAILED", "OUTPUT_MISSING")
    assert files.deletes == [("org_1", "t_text", 1)]


def test_started_records_each_new_attempt_only() -> None:
    tasks, _, _ = _run(_started(3), _started(2))

    assert tasks["t_text"].status == "DISPATCHED"
    assert tasks["t_text"].attempt == 3
    assert tasks["t_text"].last_update_at is not None


def test_the_first_start_is_dated_even_though_the_claim_wrote_attempt_1() -> None:
    claimed = utcnow() - timedelta(seconds=500)
    tasks, _, _ = _run(_started(1), text={"dispatched_at": claimed, "last_update_at": claimed})

    text = tasks["t_text"]
    assert (text.attempt, text.dispatched_at) == (1, claimed)
    assert text.last_update_at > claimed  # the wait in the queue is over


def test_a_late_success_never_overrides_a_failure_and_its_files_are_deleted() -> None:
    tasks, _, files = _run(_event(), text={"status": "FAILED", "error_code": "TIMEOUT"})

    assert tasks["t_text"].status == "FAILED"
    assert tasks["t_text"].output_files is None
    assert files.deletes == [("org_1", "t_text", 1)]


def test_a_success_of_an_older_run_is_ignored_and_its_files_are_deleted() -> None:
    tasks, _, files = _run(_event(run=1), text={"run": 2, "status": "DISPATCHED"})

    assert tasks["t_text"].status == "DISPATCHED"
    assert files.deletes == [("org_1", "t_text", 1)]


def test_the_accepted_output_is_never_deleted() -> None:
    again = _event(messageId="msg_republished")

    tasks, _, files = _run(_event(), again)

    assert tasks["t_text"].status == "SUCCEEDED"
    assert files.deletes == []


def test_a_result_for_a_task_still_pending_is_applied() -> None:
    # The publish confirm was lost, so the dispatcher put the task back, but it was delivered.
    tasks, _, _ = _run(_event(), text={"status": "PENDING", "attempt": 0})

    assert tasks["t_text"].status == "SUCCEEDED"
    assert tasks["t_text"].attempt == 1


@pytest.mark.parametrize(
    "changes",
    [
        {"companyId": "org_2"},  # another tenant
        {"campaignId": "cmp_2"},
        {"jobId": "job_2"},
        {"taskType": "MEDIA_GENERATION"},  # the task is a text task
        {"run": 2},  # a run that was never dispatched
        {"taskId": "t_gone"},
    ],
)
def test_results_that_do_not_match_the_task_change_nothing(changes: dict) -> None:
    tasks, job, files = _run(_event(**changes))

    assert tasks["t_text"].status == "DISPATCHED"
    assert job.first_asset_at is None
    assert files.deletes == []


def _compensate(files: FakeFiles, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(task_service, "COMPENSATION_DELAYS_S", (0, 0))
    asyncio.run(task_service.compensate(files, "org_1", "t_text", 1))


def test_compensation_retries_while_the_file_service_is_down(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    down = ServiceUnavailableError("File service unavailable.", 5)
    files = FakeFiles(down, down)

    _compensate(files, monkeypatch)

    assert len(files.deletes) == 3


def test_compensation_gives_up_after_three_attempts(monkeypatch: pytest.MonkeyPatch) -> None:
    down = ServiceUnavailableError("File service unavailable.", 5)
    files = FakeFiles(down, down, down, down)

    _compensate(files, monkeypatch)  # never raises: retention removes the files later

    assert len(files.deletes) == 3


def test_compensation_does_not_retry_other_errors(monkeypatch: pytest.MonkeyPatch) -> None:
    files = FakeFiles(NotFoundError("Not found."))

    _compensate(files, monkeypatch)

    assert len(files.deletes) == 1
