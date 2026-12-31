"""Results of generation and packaging tasks, and file compensation.

Only a result of the task's current run moves it, and only while the task is not final:
- started: records the attempt the worker is on (the watchdog times each attempt from here, so
  the time a task waits in the queue does not count);
- succeeded: SUCCEEDED with its output file ids; the first asset also dates the job's first
  asset, and a packaging success gives the job its package file;
- failed: FAILED with the worker's code and user-safe message.
A final state is never changed, and a result of an older run (the user retried) is ignored.
Every final state moves the job on (job_service.advance_job) in the same transaction.

Compensation (D7): files that a result produced but that will never be used are deleted from
the File Service with DELETE /internal/v1/files?companyId&taskId&run:
- a success that arrives late (old run, or the watchdog already failed the task),
- a failure, in case the worker stored part of its output before failing.
The delete runs after the commit, so the write lock is never held during an HTTP call. It is
idempotent and retried on 503/timeout; if it still fails the File Service retention (30 days)
removes the files.
"""

import asyncio
from collections.abc import Awaitable, Callable

import structlog
from sqlalchemy import and_, select, update
from sqlalchemy.ext.asyncio import AsyncSession

from app.clients.files import FilesClient
from app.core.errors import AppError, ServiceUnavailableError
from app.core.metrics import FILES_COMPENSATED
from app.db.models import Job, Task, utcnow
from app.domain.enums import TaskStatus, TaskType
from app.messaging.messages import FAILED, STARTED, SUCCEEDED, ResultEvent
from app.services import job_service

TASK_TYPES = (
    TaskType.TEXT_GENERATION.value,
    TaskType.MEDIA_GENERATION.value,
    TaskType.PACKAGING.value,
)
PACKAGE_KIND = "PACKAGE"
NOT_FINAL = (TaskStatus.PENDING.value, TaskStatus.DISPATCHED.value)
NO_OUTPUT_CODE = "OUTPUT_MISSING"
NO_OUTPUT_MESSAGE = "The asset could not be generated."
COMPENSATION_DELAYS_S = (0.5, 2.0)  # waits between the 3 attempts

AfterCommit = Callable[[], Awaitable[None]]

log = structlog.get_logger()


class TaskResults:
    """Handler of asset task results for the ResultConsumer."""

    def __init__(self, files: FilesClient) -> None:
        self._files = files

    async def apply(self, session: AsyncSession, event: ResultEvent) -> AfterCommit | None:
        """Update the task; return the compensation to run after the commit, if any."""
        task = await session.scalar(
            select(Task)
            .join(Job, Job.id == Task.job_id)
            .where(
                Task.id == event.task_id,
                Task.job_id == event.job_id,
                Task.company_id == event.company_id,  # BR1: the event cannot cross tenants
                Job.campaign_id == event.campaign_id,
            )
        )
        fields = {"task_id": event.task_id, "run": event.run, "type": event.message_type}
        if task is None or task.task_type != event.task_type:
            log.warning("task_result_unknown_task", **fields, task_type=event.task_type)
            return None
        if event.run > task.run:
            log.warning("task_result_future_run", **fields, current_run=task.run)
            return None

        current = event.run == task.run and task.status in NOT_FINAL
        if not current:
            log.info("task_result_stale", **fields, status=task.status, current_run=task.run)
            # A late success left files nobody will use. The current run's files of a task
            # that already succeeded are its accepted output: never delete those.
            accepted = task.status == TaskStatus.SUCCEEDED.value and event.run == task.run
            if event.message_type == SUCCEEDED and event.assets and not accepted:
                return self._compensation(event)
            return None

        now = utcnow()
        if event.message_type == STARTED:
            # The claim already wrote attempt 1, so the first start is seen by its date instead.
            first_start = task.last_update_at == task.dispatched_at
            if event.attempt > task.attempt or first_start:
                task.attempt = max(task.attempt, event.attempt)
                task.last_update_at = now  # the watchdog times this attempt from here
            return None
        if event.message_type == SUCCEEDED and event.assets:
            task.status = TaskStatus.SUCCEEDED.value
            task.output_files = [a.model_dump(mode="json", by_alias=True) for a in event.assets]
            task.error_code = task.error_message = None
            if task.task_type == TaskType.PACKAGING.value:
                package = next((a for a in event.assets if a.kind == PACKAGE_KIND), event.assets[0])
                values = {"package_file_id": package.file_id}
                condition = Job.id == task.job_id
            else:
                values = {"first_asset_at": now}
                condition = and_(Job.id == task.job_id, Job.first_asset_at.is_(None))
            await session.execute(update(Job).where(condition).values(**values))
            compensation = None
        else:  # failed, or a success without any file
            task.status = TaskStatus.FAILED.value
            if event.message_type == FAILED and event.error is not None:
                task.error_code, task.error_message = event.error.code, event.error.message
            else:
                task.error_code, task.error_message = NO_OUTPUT_CODE, NO_OUTPUT_MESSAGE
            compensation = self._compensation(event)
        task.attempt = max(task.attempt, event.attempt)
        task.finished_at = task.last_update_at = now
        await job_service.advance_job(session, task.job_id)
        return compensation

    def _compensation(self, event: ResultEvent) -> AfterCommit:
        async def delete_files() -> None:
            await compensate(self._files, event.company_id, event.task_id, event.run)

        return delete_files


async def compensate(files: FilesClient, company_id: str, task_id: str, run: int) -> None:
    """Delete the files of one run of a task; retried, then logged. Never raises."""
    fields = {"task_id": task_id, "run": run}
    for delay in (*COMPENSATION_DELAYS_S, None):
        try:
            deleted = await files.delete_task_files(company_id=company_id, task_id=task_id, run=run)
        except ServiceUnavailableError:
            if delay is None:
                break
            await asyncio.sleep(delay)
            continue
        except AppError as error:
            log.warning("compensation_failed", **fields, error=type(error).__name__)
            FILES_COMPENSATED.labels("failed").inc()
            return
        log.info("compensation_done", **fields, deleted=deleted)
        FILES_COMPENSATED.labels("done").inc()
        return
    log.warning("compensation_failed", **fields, error="ServiceUnavailableError")
    FILES_COMPENSATED.labels("failed").inc()
