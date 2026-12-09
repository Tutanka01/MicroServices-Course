
import unittest

from src.models.messages import (
    validate_media_task,
    MessageValidationError,
    build_started_event,
    build_success_result,
    build_failure_result,
)


def sample():
    return {
        "messageId": "msg-1",
        "messageType": "campaign.media.requested",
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
            "prompt": "Test image",
            "format": "png",
        },
    }


class MessageTests(unittest.TestCase):

    def test_valid_message(self):
        self.assertEqual(
            validate_media_task(sample()).channel,
            "LINKEDIN",
        )

    def test_video_rejected(self):
        payload = sample()
        payload["assetKind"] = "VIDEO"

        with self.assertRaises(MessageValidationError):
            validate_media_task(payload)

    def test_missing_run_rejected(self):
        payload = sample()
        del payload["run"]

        with self.assertRaises(MessageValidationError):
            validate_media_task(payload)

    def test_string_run_rejected(self):
        payload = sample()
        payload["run"] = "run-1"

        with self.assertRaises(MessageValidationError):
            validate_media_task(payload)

    def test_all_four_channels_allowed(self):
        for channel in ("LINKEDIN", "INSTAGRAM", "TIKTOK", "WEB"):
            payload = sample()
            payload["channel"] = channel

            self.assertEqual(
                validate_media_task(payload).channel,
                channel,
            )

    def test_started_event_contains_only_envelope(self):
        event = build_started_event(validate_media_task(sample()))

        self.assertEqual(
            event["messageType"],
            "campaign.task.started",
        )
        self.assertIn("occurredAt", event)
        self.assertNotIn("status", event)
        self.assertNotIn("channel", event)
        self.assertNotIn("assetKind", event)
        self.assertNotIn("assets", event)
        self.assertNotIn("error", event)

    def test_success_uses_assets(self):
        event = build_success_result(
            validate_media_task(sample()),
            {
                "fileId": "f1",
                "contentType": "image/png",
                "sizeBytes": 10,
            },
        )

        self.assertEqual(
            event["assets"],
            [
                {
                    "fileId": "f1",
                    "kind": "IMAGE",
                    "contentType": "image/png",
                    "sizeBytes": 10,
                }
            ],
        )

        self.assertIsNone(event["error"])
        self.assertNotIn("output", event)
        self.assertNotIn("status", event)
        self.assertNotIn("channel", event)
        self.assertNotIn("assetKind", event)

    def test_failure_contains_empty_assets(self):
        event = build_failure_result(
            validate_media_task(sample()),
            "PROVIDER_TIMEOUT",
            "Provider timed out",
            True,
            False,
        )

        self.assertEqual(event["assets"], [])
        self.assertEqual(event["error"]["code"], "PROVIDER_TIMEOUT")
        self.assertNotIn("output", event)
        self.assertNotIn("status", event)

    def test_events_preserve_run_and_attempt(self):
        task = validate_media_task(sample())

        events = [
            build_started_event(task),
            build_success_result(
                task,
                {
                    "fileId": "f1",
                    "contentType": "image/png",
                    "sizeBytes": 10,
                },
            ),
            build_failure_result(
                task,
                "PROVIDER_TIMEOUT",
                "Provider timed out",
                True,
                False,
            ),
        ]

        for event in events:
            with self.subTest(messageType=event["messageType"]):
                self.assertEqual(event["run"], 1)
                self.assertIsInstance(event["run"], int)

                self.assertEqual(event["attempt"], 1)
                self.assertIsInstance(event["attempt"], int)


if __name__ == "__main__":
    unittest.main()
