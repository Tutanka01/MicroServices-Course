"""Enumerations shared by the models and the services (SAD section 3)."""

from enum import StrEnum


class Channel(StrEnum):
    LINKEDIN = "LINKEDIN"
    INSTAGRAM = "INSTAGRAM"
    TIKTOK = "TIKTOK"
    WEB = "WEB"


class CampaignStatus(StrEnum):
    CREATED = "CREATED"
    BRIEF_UPLOADED = "BRIEF_UPLOADED"
    ANALYSED = "ANALYSED"
    ANALYSIS_FAILED = "ANALYSIS_FAILED"


class AnalysisStatus(StrEnum):
    PENDING = "PENDING"
    ANALYSING = "ANALYSING"
    ANALYSED = "ANALYSED"
    FAILED = "FAILED"


class JobStatus(StrEnum):
    QUEUED = "QUEUED"
    RUNNING = "RUNNING"
    PACKAGING = "PACKAGING"
    SUCCEEDED = "SUCCEEDED"
    PARTIALLY_SUCCEEDED = "PARTIALLY_SUCCEEDED"
    FAILED = "FAILED"


class TaskStatus(StrEnum):
    PENDING = "PENDING"
    DISPATCHED = "DISPATCHED"
    SUCCEEDED = "SUCCEEDED"
    FAILED = "FAILED"


class TaskType(StrEnum):
    TEXT_GENERATION = "TEXT_GENERATION"
    MEDIA_GENERATION = "MEDIA_GENERATION"
    PACKAGING = "PACKAGING"
