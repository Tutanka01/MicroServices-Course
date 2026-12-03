"""Job progression: from its assets to packaging, and to its final status.

Called in the same transaction as every change that can make a task final, so it always sees
the latest state (the caller already holds the SQLite write lock):
- RUNNING, every asset final, none succeeded: FAILED, nothing to package.
- RUNNING, every asset final, at least one succeeded: PACKAGING, with a PENDING packaging task
  that the dispatcher publishes (a packaging task left by an earlier run starts a new run).
- PACKAGING, packaging succeeded: SUCCEEDED when every asset succeeded, else
  PARTIALLY_SUCCEEDED. The package lists the failed assets too.
- PACKAGING, packaging failed: FAILED.
"""

import structlog
from sqlalchemy import literal_column, select
from sqlalchemy.ext.asyncio import AsyncSession

from app.core.metrics import JOB_DURATION, JOBS_FINISHED
from app.db.models import Job, Task, utcnow
from app.domain.enums import JobStatus, TaskStatus, TaskType

FINAL = (TaskStatus.SUCCEEDED.value, TaskStatus.FAILED.value)
PACKAGING = TaskType.PACKAGING.value

log = structlog.get_logger()


async def job_tasks(session: AsyncSession, job_id: str) -> tuple[list[Task], Task | None]:
    """Asset tasks in plan order, and the packaging task if there is one."""
    tasks = (
        await session.scalars(
            select(Task).where(Task.job_id == job_id).order_by(literal_column("tasks.rowid"))
        )
    ).all()
    assets = [task for task in tasks if task.task_type != PACKAGING]
    packaging = next((task for task in tasks if task.task_type == PACKAGING), None)
    return assets, packaging


async def advance_job(session: AsyncSession, job_id: str) -> None:
    """Move the job one step if its tasks allow it. The caller commits."""
    job = await session.get(Job, job_id)
    if job is None or job.status not in (JobStatus.RUNNING.value, JobStatus.PACKAGING.value):
        return
    assets, packaging = await job_tasks(session, job_id)

    if job.status == JobStatus.RUNNING.value:
        if any(task.status not in FINAL for task in assets):
            return
        if not any(task.status == TaskStatus.SUCCEEDED.value for task in assets):
            _finish(job, JobStatus.FAILED)
            return
        job.status = JobStatus.PACKAGING.value
        if packaging is None:
            session.add(
                Task(
                    job_id=job.id,
                    company_id=job.company_id,
                    task_type=PACKAGING,
                    status=TaskStatus.PENDING.value,
                    attempt=0,
                    run=1,
                )  # fmt: skip
            )
        else:  # a retry changed the assets: package again in a new run
            packaging.run += 1
            packaging.status = TaskStatus.PENDING.value
            packaging.attempt = 0
            packaging.output_file_ids = packaging.error_code = packaging.error_message = None
            packaging.dispatched_at = packaging.finished_at = None
        log.info("job_packaging", job_id=job.id)
        return

    if packaging is None or packaging.status not in FINAL:
        return
    if packaging.status == TaskStatus.FAILED.value:
        _finish(job, JobStatus.FAILED)
    elif all(task.status == TaskStatus.SUCCEEDED.value for task in assets):
        _finish(job, JobStatus.SUCCEEDED)
    else:
        _finish(job, JobStatus.PARTIALLY_SUCCEEDED)


def _finish(job: Job, status: JobStatus) -> None:
    job.status = status.value
    job.finished_at = utcnow()
    JOBS_FINISHED.labels(status.value).inc()
    JOB_DURATION.labels(status.value).observe((job.finished_at - job.created_at).total_seconds())
    log.info("job_finished", job_id=job.id, status=status.value)
