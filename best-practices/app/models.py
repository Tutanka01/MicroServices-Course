"""Data shapes of the API: allowed channels and response bodies."""

from enum import StrEnum
from typing import Any

from pydantic import BaseModel


class Channel(StrEnum):
    """The only channels the platform supports."""

    LINKEDIN = "LINKEDIN"
    INSTAGRAM = "INSTAGRAM"
    TIKTOK = "TIKTOK"
    WEB = "WEB"


class GuidelineResponse(BaseModel):
    """One version of the guidelines of a channel, as the API returns it."""

    channel: Channel
    version: str
    rules: dict[str, Any]
    formatSpecifications: dict[str, Any]
    changeNote: str
    publishedAt: str
    active: bool