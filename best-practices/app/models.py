"""Data shapes of the API: allowed channels, asset kinds and response bodies."""

from enum import StrEnum
from typing import Annotated

from pydantic import BaseModel, ConfigDict, Field, StringConstraints


class Channel(StrEnum):
    """The only channels the platform supports."""

    LINKEDIN = "LINKEDIN"
    INSTAGRAM = "INSTAGRAM"
    TIKTOK = "TIKTOK"
    WEB = "WEB"


class AssetKind(StrEnum):
    """Text assets generated for the channels (same names as the generation-worker)."""

    POST = "POST"
    ARTICLE = "ARTICLE"
    CAPTION = "CAPTION"
    HASHTAGS = "HASHTAGS"
    VIDEO_SCRIPT = "VIDEO_SCRIPT"
    BLOG_ARTICLE = "BLOG_ARTICLE"
    META_DESCRIPTION = "META_DESCRIPTION"


# Which assets each channel has (generation-worker catalogue, agreed with the campaign-manager)
CHANNEL_ASSETS = {
    Channel.LINKEDIN: {AssetKind.POST, AssetKind.ARTICLE},
    Channel.INSTAGRAM: {AssetKind.CAPTION, AssetKind.HASHTAGS},
    Channel.TIKTOK: {AssetKind.VIDEO_SCRIPT, AssetKind.CAPTION},
    Channel.WEB: {AssetKind.BLOG_ARTICLE, AssetKind.META_DESCRIPTION},
}


class FormatSpec(BaseModel):
    """Measurable limits of one asset, readable by a machine. A missing limit means "no limit"."""

    model_config = ConfigDict(extra="forbid")  # an unknown limit name is an error, not ignored

    maxChars: int | None = Field(default=None, ge=1)
    minWords: int | None = Field(default=None, ge=1)
    maxWords: int | None = Field(default=None, ge=1)
    minHashtags: int | None = Field(default=None, ge=0)
    maxHashtags: int | None = Field(default=None, ge=0)


class GuidelineResponse(BaseModel):
    """One version of the guidelines of a channel, as the API returns it."""

    channel: Channel
    version: str
    rules: list[str]  # free-text rules, given to the LLM as data
    formatSpecifications: dict[AssetKind, FormatSpec]
    changeNote: str
    publishedAt: str
    active: bool


class ActiveVersion(BaseModel):
    """The active guideline version of one channel (the campaign-manager pins it when a job starts)."""

    channel: Channel
    version: str


RuleText = Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=500)]


class GuidelinePublish(BaseModel):
    """Body of PUT /api/v1/admin/guidelines/{channel}: the full content of the next version."""

    model_config = ConfigDict(extra="forbid")

    rules: Annotated[list[RuleText], Field(min_length=1, max_length=30)]
    formatSpecifications: dict[AssetKind, FormatSpec]
    changeNote: RuleText


class VersionSummary(BaseModel):
    """One line of the version history of a channel."""

    version: str
    changeNote: str
    publishedAt: str
    active: bool


class ChangeStatus(StrEnum):
    """PENDING = the admin has not published a new version of that channel since the change."""

    PENDING = "PENDING"
    REVIEWED = "REVIEWED"


class DetectedChange(BaseModel):
    """A change the poller found in a public source of a channel."""

    id: int
    channel: Channel
    sourceUrl: str
    oldHash: str
    newHash: str
    detectedAt: str
    status: ChangeStatus
    reviewedInVersion: str | None = None
