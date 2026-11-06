from src.models.result import MediaResult

result = MediaResult(
    messageId="msg-002",
    messageType="MEDIA_GENERATION_RESULT",
    schemaVersion="1.0",
    jobId="job-123",
    taskId="task-456",
    campaignId="campaign-789",
    companyId="company-001",
    attempt=1,
    correlationId="corr-001",
    status="SUCCEEDED",
    outputRef="media/image-001.png"
)

print(result.model_dump(by_alias=True))