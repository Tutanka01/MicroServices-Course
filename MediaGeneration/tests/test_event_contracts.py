
import json
import unittest
from pathlib import Path

from jsonschema import Draft202012Validator, FormatChecker

from src.models.messages import (
    validate_media_task,
    build_started_event,
    build_success_result,
    build_failure_result,
)


CONTRACTS_DIR = Path(__file__).resolve().parents[1] / "contracts"


def sample_task():
    return {
        "messageId": "msg-1",
        "messageType": "campaign.media.task",
        "schemaVersion": "1.0",
        "taskType": "MEDIA_GENERATION",
        "jobId": "job-1",
        "taskId": "task-1",
        "campaignId": "campaign-1",
        "companyId": "company-1",
        "attempt": 1,
        "correlationId": "corr-1",
        "run": 1,
        "channel": "LINKEDIN",
        "assetKind": "IMAGE",
        "input": {
            "prompt": "Create a professional LinkedIn image",
            "format": "png",
            "brandProfileVersion": "1.0",
            "guidelineVersion": "1.0",
            "analysis": {
                "summary": "A test campaign summary",
                "keyMessages": [
                    "Innovation",
                    "Industrial transformation"
                ]
            }
        }
    }


def load_validator(filename):
    schema_path = CONTRACTS_DIR / filename

    with schema_path.open(encoding="utf-8") as file:
        schema = json.load(file)

    Draft202012Validator.check_schema(schema)

    return Draft202012Validator(
        schema,
        format_checker=FormatChecker()
    )


class EventContractTests(unittest.TestCase):

    def setUp(self):
        self.task = validate_media_task(sample_task())

    def test_published_examples_match_contracts(self):
        examples = json.loads((CONTRACTS_DIR / "examples.json").read_text(encoding="utf-8"))
        load_validator("media-task.schema.json").validate(examples["mediaTask"])
        validate_media_task(examples["mediaTask"])
        for name, state in (("taskStarted", "started"), ("taskSucceeded", "succeeded"), ("taskFailed", "failed")):
            load_validator(f"campaign.task.{state}.schema.json").validate(examples[name])

    def test_started_event_matches_contract(self):
        event = build_started_event(self.task)

        validator = load_validator(
            "campaign.task.started.schema.json"
        )

        validator.validate(event)

    def test_succeeded_event_matches_contract(self):
        event = build_success_result(
            self.task,
            {
                "fileId": "file-123",
                "contentType": "image/png",
                "sizeBytes": 12345
            }
        )

        validator = load_validator(
            "campaign.task.succeeded.schema.json"
        )

        validator.validate(event)

    def test_failed_event_matches_contract(self):
        event = build_failure_result(
            self.task,
            "PROVIDER_TIMEOUT",
            "Provider timed out",
            True,
            False
        )

        validator = load_validator(
            "campaign.task.failed.schema.json"
        )

        validator.validate(event)


if __name__ == "__main__":
    unittest.main()
