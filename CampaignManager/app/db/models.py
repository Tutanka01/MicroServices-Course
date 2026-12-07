"""SQLAlchemy models of campaign_db (SAD section 3).

Every table carries company_id and every query must filter by it (BR1).
Every status change must be an UPDATE ... WHERE status IN (allowed states).
"""

import uuid
from datetime import UTC, datetime

from sqlalchemy import JSON, Boolean, DateTime, ForeignKey, Index, Integer, String, Text
from sqlalchemy.orm import DeclarativeBase, Mapped, mapped_column
from sqlalchemy.types import TypeDecorator

from app.domain.enums import AnalysisStatus, CampaignStatus, JobStatus, TaskStatus


def new_id(prefix: str) -> str:
    """Return a prefixed id such as cmp_<uuid4 hex>."""
    return f"{prefix}_{uuid.uuid4().hex}"


def utcnow() -> datetime:
    return datetime.now(UTC)


class UTCDateTime(TypeDecorator):
    """Store UTC and return aware datetimes, because SQLite drops tzinfo."""

    impl = DateTime
    cache_ok = True

    def process_bind_param(self, value: datetime | None, dialect: object) -> datetime | None:
        if value is None:
            return None
        if value.tzinfo is None:
            raise ValueError("naive datetime: use timezone-aware UTC values")
        return value.astimezone(UTC)

    def process_result_value(self, value: datetime | None, dialect: object) -> datetime | None:
        return None if value is None else value.replace(tzinfo=UTC)


class Base(DeclarativeBase):
    type_annotation_map = {datetime: UTCDateTime}


class Campaign(Base):
    __tablename__ = "campaigns"
    __table_args__ = (Index("ix_campaigns_company_created", "company_id", "created_at"),)

    id: Mapped[str] = mapped_column(String, primary_key=True, default=lambda: new_id("cmp"))
    company_id: Mapped[str] = mapped_column(String)
    created_by: Mapped[str] = mapped_column(String)
    name: Mapped[str] = mapped_column(String)
    channels: Mapped[list] = mapped_column(JSON)
    status: Mapped[str] = mapped_column(String, default=CampaignStatus.CREATED)
    created_at: Mapped[datetime] = mapped_column(default=utcnow)
    updated_at: Mapped[datetime] = mapped_column(default=utcnow, onupdate=utcnow)


class Brief(Base):
    __tablename__ = "briefs"

    id: Mapped[str] = mapped_column(String, primary_key=True, default=lambda: new_id("brf"))
    campaign_id: Mapped[str] = mapped_column(ForeignKey("campaigns.id"))
    company_id: Mapped[str] = mapped_column(String)
    file_id: Mapped[str] = mapped_column(String)
    filename: Mapped[str] = mapped_column(String)
    content_type: Mapped[str] = mapped_column(String)
    size_bytes: Mapped[int] = mapped_column(Integer)
    analysis_status: Mapped[str] = mapped_column(String, default=AnalysisStatus.PENDING)
    analysis_summary: Mapped[dict | None] = mapped_column(JSON)
    analysis_error: Mapped[str | None] = mapped_column(Text)
    uploaded_at: Mapped[datetime] = mapped_column(default=utcnow)
    analysed_at: Mapped[datetime | None]


class Job(Base):
    __tablename__ = "jobs"
    __table_args__ = (Index("ix_jobs_company_status", "company_id", "status"),)

    id: Mapped[str] = mapped_column(String, primary_key=True, default=lambda: new_id("job"))
    campaign_id: Mapped[str] = mapped_column(ForeignKey("campaigns.id"))
    company_id: Mapped[str] = mapped_column(String)
    created_by: Mapped[str] = mapped_column(String)
    status: Mapped[str] = mapped_column(String, default=JobStatus.QUEUED)
    include_media: Mapped[bool] = mapped_column(Boolean, default=False)
    brand_profile_version: Mapped[str | None] = mapped_column(String)
    guideline_versions: Mapped[dict | None] = mapped_column(JSON)  # channel -> version
    # Copy of the analysis output.summary, frozen when the job is created.
    analysis_snapshot: Mapped[dict | None] = mapped_column(JSON)
    package_file_id: Mapped[str | None] = mapped_column(String)
    created_at: Mapped[datetime] = mapped_column(default=utcnow)
    started_at: Mapped[datetime | None]
    first_asset_at: Mapped[datetime | None]
    finished_at: Mapped[datetime | None]


class Task(Base):
    __tablename__ = "tasks"
    __table_args__ = (
        Index("ix_tasks_job_status", "job_id", "status"),
        Index("ix_tasks_status_last_update", "status", "last_update_at"),
    )

    id: Mapped[str] = mapped_column(String, primary_key=True, default=lambda: new_id("task"))
    job_id: Mapped[str] = mapped_column(ForeignKey("jobs.id"))
    company_id: Mapped[str] = mapped_column(String)
    task_type: Mapped[str] = mapped_column(String)
    channel: Mapped[str | None] = mapped_column(String)  # none for PACKAGING
    asset_kind: Mapped[str | None] = mapped_column(String)
    status: Mapped[str] = mapped_column(String, default=TaskStatus.PENDING)
    # CM sets attempt=1 on dispatch and the worker raises it on each retry.
    attempt: Mapped[int] = mapped_column(Integer, default=0)
    # A retry keeps the task id, raises run and resets attempt to 1.
    run: Mapped[int] = mapped_column(Integer, default=1)
    # Assets of the accepted result, as the worker sent them: fileId, kind, contentType,
    # sizeBytes. The package request needs all of them.
    output_files: Mapped[list | None] = mapped_column(JSON)
    error_code: Mapped[str | None] = mapped_column(String)
    error_message: Mapped[str | None] = mapped_column(Text)
    dispatched_at: Mapped[datetime | None]
    last_update_at: Mapped[datetime | None]
    finished_at: Mapped[datetime | None]


class IdempotencyKey(Base):
    __tablename__ = "idempotency_keys"

    company_id: Mapped[str] = mapped_column(String, primary_key=True)
    key: Mapped[str] = mapped_column(String, primary_key=True)
    request_hash: Mapped[str] = mapped_column(String)
    job_id: Mapped[str | None] = mapped_column(String)
    response_body: Mapped[dict | None] = mapped_column(JSON)
    created_at: Mapped[datetime] = mapped_column(default=utcnow)


class UploadEvent(Base):
    __tablename__ = "upload_events"

    id: Mapped[int] = mapped_column(Integer, primary_key=True, autoincrement=True)
    company_id: Mapped[str] = mapped_column(String)
    created_at: Mapped[datetime] = mapped_column(default=utcnow)


class ProcessedMessage(Base):
    """Message ids already handled, so duplicate deliveries are ignored."""

    __tablename__ = "processed_messages"

    message_id: Mapped[str] = mapped_column(String, primary_key=True)
    processed_at: Mapped[datetime] = mapped_column(default=utcnow)
