
from pydantic import BaseModel, ConfigDict, Field


class MediaTask(BaseModel):
    """Represents an incoming media generation task."""

    model_config = ConfigDict(populate_by_name=True)

    # Common message fields
    message_id: str = Field(alias="messageId")
    message_type: str = Field(alias="messageType")
    schema_version: str = Field(alias="schemaVersion")

    job_id: str = Field(alias="jobId")
    task_id: str = Field(alias="taskId")
    campaign_id: str = Field(alias="campaignId")
    company_id: str = Field(alias="companyId")

    attempt: int
    correlation_id: str = Field(alias="correlationId")

    # Proposed media-specific fields
    prompt: str
    channel: str
    media_type: str = Field(alias="mediaType")
