
from pydantic import BaseModel, ConfigDict, Field
from typing import Literal


class MediaResult(BaseModel):
    """Represents the result of a media generation task."""

    model_config = ConfigDict(populate_by_name=True)

    message_id: str = Field(alias="messageId")
    message_type: str = Field(alias="messageType")
    schema_version: str = Field(alias="schemaVersion")

    job_id: str = Field(alias="jobId")
    task_id: str = Field(alias="taskId")
    campaign_id: str = Field(alias="campaignId")
    company_id: str = Field(alias="companyId")

    attempt: int
    correlation_id: str = Field(alias="correlationId")

    status: Literal["SUCCEEDED", "FAILED"]
    output_ref: str | None = Field(default=None, alias="outputRef")
    error: str | None = None
