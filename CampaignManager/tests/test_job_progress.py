from sqlalchemy import select

from app.config import Settings
from app.db.models import Campaign, Job, Task
from app.messaging.consumer import ResultConsumer
from app.services import dispatch_service, job_service
from app.services.task_service import TASK_TYPES, TaskResults
from tests.utils.fakes import SUMMARY, FakeBroker
from tests.utils.messages import FakeIncoming, result, run_with_db

FAILURE = {
    "code": "AI_CONTENT_REFUSED", "message": "The AI provider refused the content.",
    "retryable": False, "retriesExhausted": False,
}  # fmt: skip
TEXT_FILE = {"fileId": "fil_text", "kind": "POST", "contentType": "text/markdown", "sizeBytes": 9}
IMAGE_FILE = {"fileId": "fil_img", "kind": "IMAGE", "contentType": "image/png", "sizeBytes": 99}
ZIP_FILE = {"fileId": "fil_zip", "kind": "PACKAGE", "contentType": "application/zip",
            "sizeBytes": 999}  # fmt: skip


class NoFiles:
    async def delete_task_files(self, **kwargs) -> int:
        return 0


def _result(task_id: str, task_type: str, outcome: str = "succeeded", **changes) -> dict:
    body = {
        "messageId": f"msg_{task_id}_{outcome}", "messageType": f"campaign.task.{outcome}",
        "jobId": "job_1", "taskId": task_id, "taskType": task_type, "output": None,
        "assets": [], **changes,
    }  # fmt: skip
    if outcome == "failed":
        body["error"] = FAILURE
    return result(**body)


def _text(outcome: str = "succeeded") -> dict:
    assets = [TEXT_FILE] if outcome == "succeeded" else []
    return _result("t_text", "TEXT_GENERATION", outcome, assets=assets)


def _image(outcome: str = "succeeded") -> dict:
    assets = [IMAGE_FILE] if outcome == "succeeded" else []
    return _result("t_img", "MEDIA_GENERATION", outcome, assets=assets)


def _flow(*steps, packaging: Task | None = None):
    """Seed a RUNNING job with a text and an image task, then run the steps in order:
    a dict is a result to consume, a FakeBroker a dispatch pass, a callable gets the
    packaging task id and returns a result. Returns (job, tasks by type)."""

    async def scenario(sessionmaker):
        async with sessionmaker() as session:
            session.add(Campaign(id="cmp_1", company_id="org_1", created_by="usr_1",
                                 name="Spring launch", channels=["LINKEDIN"]))  # fmt: skip
            await session.flush()
            session.add(Job(id="job_1", campaign_id="cmp_1", company_id="org_1",
                            created_by="usr_1", status="RUNNING",
                            brand_profile_version="brand_v3",
                            guideline_versions={"LINKEDIN": "v2"},
                            analysis_snapshot=SUMMARY))  # fmt: skip
            await session.flush()
            for task_id, task_type, kind in (
                ("t_text", "TEXT_GENERATION", "POST"), ("t_img", "MEDIA_GENERATION", "IMAGE"),
            ):  # fmt: skip
                session.add(Task(id=task_id, job_id="job_1", company_id="org_1",
                                 task_type=task_type, channel="LINKEDIN", asset_kind=kind,
                                 status="DISPATCHED", attempt=1, run=1))  # fmt: skip
            if packaging is not None:
                session.add(packaging)
            await session.commit()

        consumer = ResultConsumer(
            sessionmaker, dict.fromkeys(TASK_TYPES, TaskResults(NoFiles()).apply)
        )
        settings = Settings()
        for step in steps:
            if isinstance(step, FakeBroker):
                await dispatch_service.dispatch_pending_tasks(
                    sessionmaker, step, settings.rabbitmq_publish_timeout_s, 100
                )
                continue
            if callable(step):
                async with sessionmaker() as session:
                    _, package_task = await job_service.job_tasks(session, "job_1")
                step = step(package_task.id)
            message = FakeIncoming(step)
            await consumer.on_message(message)
            assert message.settled == "ack"

        async with sessionmaker() as session:
            tasks = (await session.scalars(select(Task))).all()
            return await session.get(Job, "job_1"), {task.task_type: task for task in tasks}

    return run_with_db(scenario)


def _package(outcome: str = "succeeded"):
    def build(task_id: str) -> dict:
        assets = [ZIP_FILE] if outcome == "succeeded" else []
        return _result(task_id, "PACKAGING", outcome, assets=assets)

    return build


def test_all_assets_succeed_then_the_package_finishes_the_job() -> None:
    broker = FakeBroker()

    job, tasks = _flow(_text(), _image(), broker, _package())

    [(queue, message)] = broker.published
    assert queue == "campaign.package"
    assert message["messageType"] == "campaign.package.requested"
    assert message["taskType"] == "PACKAGING"
    assert message["correlationId"] == "job_1"
    assert message["input"]["campaignName"] == "Spring launch"
    assert message["input"]["brandProfileVersion"] == "brand_v3"
    assert message["input"]["assets"] == [
        {"taskId": "t_text", "taskType": "TEXT_GENERATION", "channel": "LINKEDIN",
         "assetKind": "POST", "status": "SUCCEEDED", "guidelineVersion": "v2",
         "fileId": "fil_text", "contentType": "text/markdown", "sizeBytes": 9},
        {"taskId": "t_img", "taskType": "MEDIA_GENERATION", "channel": "LINKEDIN",
         "assetKind": "IMAGE", "status": "SUCCEEDED", "guidelineVersion": "v2",
         "fileId": "fil_img", "contentType": "image/png", "sizeBytes": 99},
    ]  # fmt: skip
    assert job.status == "SUCCEEDED"
    assert job.package_file_id == "fil_zip"
    assert job.finished_at is not None
    assert tasks["PACKAGING"].status == "SUCCEEDED"


def test_a_failed_asset_is_listed_with_its_error_and_the_job_is_partial() -> None:
    broker = FakeBroker()

    job, _ = _flow(_text(), _image("failed"), broker, _package())

    image = broker.published[0][1]["input"]["assets"][1]
    assert image["status"] == "FAILED"
    assert image["error"] == {"code": "AI_CONTENT_REFUSED",
                              "message": "The AI provider refused the content."}  # fmt: skip
    assert "fileId" not in image
    assert job.status == "PARTIALLY_SUCCEEDED"
    assert job.package_file_id == "fil_zip"


def test_the_job_waits_for_every_asset() -> None:
    job, tasks = _flow(_text())

    assert job.status == "RUNNING"
    assert "PACKAGING" not in tasks


def test_nothing_to_package_when_every_asset_failed() -> None:
    broker = FakeBroker()

    job, tasks = _flow(_text("failed"), _image("failed"), broker)

    assert job.status == "FAILED"
    assert job.finished_at is not None
    assert "PACKAGING" not in tasks
    assert broker.published == []


def test_a_failed_package_fails_the_job() -> None:
    job, tasks = _flow(_text(), _image(), FakeBroker(), _package("failed"))

    assert job.status == "FAILED"
    assert job.package_file_id is None
    assert tasks["PACKAGING"].error_code == "AI_CONTENT_REFUSED"


def test_a_packaging_task_from_an_earlier_run_is_reused_in_a_new_run() -> None:
    old = Task(id="t_pkg", job_id="job_1", company_id="org_1", task_type="PACKAGING",
               status="FAILED", attempt=4, run=1, error_code="INTERNAL_ERROR")  # fmt: skip
    broker = FakeBroker()

    job, tasks = _flow(_text(), _image(), broker, packaging=old)

    packaging = tasks["PACKAGING"]
    assert job.status == "PACKAGING"
    assert (packaging.id, packaging.run, packaging.status) == ("t_pkg", 2, "DISPATCHED")
    assert packaging.error_code is None
    assert broker.published[0][1]["run"] == 2
