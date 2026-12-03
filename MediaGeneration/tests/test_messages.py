import unittest
from src.models.messages import validate_media_task, MessageValidationError

VALID = {
    "messageId": "msg-1", "messageType": "MEDIA_GENERATION",
    "schemaVersion": "1.0", "jobId": "job-1", "taskId": "task-1",
    "campaignId": "campaign-1", "companyId": "company-1", "attempt": 1,
    "correlationId": "corr-1", "prompt": "A test image", "mediaType": "IMAGE",
    "run": 1,
}

class MessageValidationTests(unittest.TestCase):
    def test_valid_message(self):
        validate_media_task(VALID)

    def test_missing_run_is_rejected(self):
        payload = dict(VALID)
        payload.pop("run")
        with self.assertRaises(MessageValidationError):
            validate_media_task(payload)

if __name__ == "__main__":
    unittest.main()
