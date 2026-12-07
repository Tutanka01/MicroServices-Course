"""Message contracts, schema 1.x (ADR-04).

Outgoing, published by this service:
- campaign.analysis.requested: Campaign_Analysis_Worker/contracts
- campaign.generation.requested and campaign.package.requested: campaign-generation-worker/contracts
- campaign.media.task: what MediaGeneration/src/models/messages.py validates

Incoming on campaign.results, from every worker: campaign.task.started, campaign.task.succeeded
and campaign.task.failed. Any schemaVersion 1.x is accepted and unknown fields are ignored, so a
worker can add fields within 1.x without breaking this service.
"""

import json
from datetime import datetime
from typing import Annotated, Literal

from pydantic import BaseModel, ConfigDict, Field, ValidationError, model_validator
from pydantic.alias_generators import to_camel

from app.db.models import new_id
from app.domain.enums import Channel

SCHEMA_VERSION = "1.0"
MAX_ATTEMPTS = 4  # BR7
MAX_PACKAGE_ASSETS = 50
MAX_PROMPT_CHARS = 1000

Id = Annotated[str, Field(pattern=r"^[A-Za-z0-9_-]{1,64}$")]
VersionLabel = Annotated[str, Field(pattern=r"^[A-Za-z0-9._-]{1,64}$")]
CorrelationId = Annotated[str, Field(pattern=r"^[A-Za-z0-9._:-]{1,128}$")]
SchemaVersion = Annotated[str, Field(pattern=r"^1\.[0-9]+$")]
Text = Annotated[str, Field(min_length=1, pattern=r"\S")]
TextAssetKind = Literal[
    "POST", "ARTICLE", "CAPTION", "HASHTAGS", "VIDEO_SCRIPT", "BLOG_ARTICLE", "META_DESCRIPTION"
]
AssetKind = Annotated[str, Field(pattern=r"^[A-Z][A-Z_]{0,31}$")]  # text kinds and IMAGE


class _Model(BaseModel):
    """camelCase on the wire, snake_case in Python; unknown fields are dropped."""

    model_config = ConfigDict(
        alias_generator=to_camel, populate_by_name=True, extra="ignore", frozen=True
    )


class _Envelope(_Model):
    message_id: Id
    schema_version: SchemaVersion
    job_id: Id
    task_id: Id
    campaign_id: Id
    company_id: Id
    run: int = Field(ge=1)
    attempt: int = Field(ge=1, le=MAX_ATTEMPTS)
    correlation_id: CorrelationId


class Outgoing(_Envelope):
    """Base of the messages this service publishes. A new message gets a new messageId."""

    message_id: Id = Field(default_factory=lambda: new_id("msg"))
    schema_version: SchemaVersion = SCHEMA_VERSION

    def to_body(self) -> bytes:
        payload = self.model_dump(mode="json", by_alias=True, exclude_none=True)
        return json.dumps(payload, separators=(",", ":")).encode()


# Brief analysis --------------------------------------------------------------------------


class BriefSummary(_Model):
    """output.summary of the analysis result, sent unchanged as input.analysis of every text
    task (frozen at job creation)."""

    summary: Text
    key_messages: list[str] = Field(min_length=1)
    source_language: str | None = None
    objectives: list[str] | None = None
    target_audience: str | None = None
    product_facts: list[str] | None = None
    tone: str | None = None
    call_to_action: str | None = None


class AnalysisInput(_Model):
    brief_file_id: Id


class AnalysisRequested(Outgoing):
    message_type: Literal["campaign.analysis.requested"] = "campaign.analysis.requested"
    task_type: Literal["BRIEF_ANALYSIS"] = "BRIEF_ANALYSIS"
    input: AnalysisInput


# Text generation -------------------------------------------------------------------------


class GenerationInput(_Model):
    brief_file_id: Id | None = None
    channel: Channel
    asset_kind: TextAssetKind
    brand_profile_version: VersionLabel
    guideline_version: VersionLabel
    analysis: BriefSummary


class GenerationRequested(Outgoing):
    message_type: Literal["campaign.generation.requested"] = "campaign.generation.requested"
    task_type: Literal["TEXT_GENERATION"] = "TEXT_GENERATION"
    input: GenerationInput


# Media generation ------------------------------------------------------------------------


class MediaInput(_Model):
    """A ready prompt for the image provider, plus the pinned versions and the analysis."""

    prompt: Annotated[str, Field(min_length=1, max_length=MAX_PROMPT_CHARS)]
    format: Literal["png"] = "png"  # the media worker produces PNG images only
    brand_profile_version: VersionLabel
    guideline_version: VersionLabel
    analysis: BriefSummary


class MediaRequested(Outgoing):
    """campaign.media.task, in the shape the Media Generation Worker validates: taskType,
    channel and assetKind at the top level. Its results follow the shared campaign.task.*
    contract, like every other worker's."""

    message_type: Literal["campaign.media.task"] = "campaign.media.task"
    task_type: Literal["MEDIA_GENERATION"] = "MEDIA_GENERATION"
    channel: Channel
    asset_kind: Literal["IMAGE"] = "IMAGE"
    input: MediaInput


# Packaging -------------------------------------------------------------------------------


class PackageAssetError(_Model):
    code: str
    message: str


class PackageAsset(_Model):
    task_id: Id
    task_type: Literal["TEXT_GENERATION", "MEDIA_GENERATION"]
    channel: Channel
    asset_kind: AssetKind
    status: Literal["SUCCEEDED", "FAILED"]
    guideline_version: VersionLabel
    file_id: Id | None = None
    content_type: str | None = None
    size_bytes: int | None = Field(default=None, ge=1)
    error: PackageAssetError | None = None

    @model_validator(mode="after")
    def _details_match_status(self) -> "PackageAsset":
        # The generation worker rejects a delivered asset without its file details
        # (campaign.package.requested.schema.json), which would fail the whole job.
        if self.status == "SUCCEEDED" and None in (
            self.file_id,
            self.content_type,
            self.size_bytes,
        ):
            raise ValueError("a SUCCEEDED asset needs fileId, contentType and sizeBytes")
        if self.status == "FAILED" and self.error is None:
            raise ValueError("a FAILED asset needs an error")
        return self


class PackageInput(_Model):
    campaign_name: Text
    brand_profile_version: VersionLabel
    assets: list[PackageAsset] = Field(max_length=MAX_PACKAGE_ASSETS)


class PackageRequested(Outgoing):
    message_type: Literal["campaign.package.requested"] = "campaign.package.requested"
    task_type: Literal["PACKAGING"] = "PACKAGING"
    input: PackageInput


# Results (campaign.results) --------------------------------------------------------------

STARTED = "campaign.task.started"
SUCCEEDED = "campaign.task.succeeded"
FAILED = "campaign.task.failed"


class ResultAsset(_Model):
    file_id: Id
    kind: AssetKind
    content_type: str
    size_bytes: int = Field(ge=1)


class ResultError(_Model):
    code: str
    message: str
    retryable: bool = False
    retries_exhausted: bool = False


class ResultEvent(_Envelope):
    """started, succeeded or failed, from any worker. taskType stays a plain string here; the
    consumer checks it against the task it belongs to."""

    message_type: Literal[
        "campaign.task.started", "campaign.task.succeeded", "campaign.task.failed"
    ]
    task_type: Annotated[str, Field(pattern=r"^[A-Z][A-Z_]{0,31}$")]
    occurred_at: datetime
    assets: list[ResultAsset] = []
    output: dict | None = None
    error: ResultError | None = None

    @model_validator(mode="after")
    def _error_matches_outcome(self) -> "ResultEvent":
        if self.message_type == FAILED and self.error is None:
            raise ValueError("campaign.task.failed needs an error")
        if self.message_type != FAILED and self.error is not None:
            raise ValueError(f"{self.message_type} must not carry an error")
        return self


class InvalidMessageError(ValueError):
    """The body is not a valid 1.x result. Carries no part of the body, only the reason."""


def parse_result(body: bytes) -> ResultEvent:
    try:
        return ResultEvent.model_validate_json(body)
    except ValidationError as error:
        fields = sorted({".".join(map(str, item["loc"])) for item in error.errors()})
        raise InvalidMessageError(f"invalid fields: {', '.join(fields) or 'body'}") from None
