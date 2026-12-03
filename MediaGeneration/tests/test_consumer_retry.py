
import json
import unittest
from types import SimpleNamespace
from unittest.mock import Mock

from src.messaging.consumer import MediaWorker


def sample(attempt=1):
    return {
        "messageId": f"task-{attempt}",
        "messageType": "campaign.media.requested",
        "schemaVersion": "1.0",
        "taskType": "MEDIA_GENERATION",
        "jobId": "job-1",
        "taskId": "task-1",
        "campaignId": "campaign-1",
        "companyId": "company-1",
        "attempt": attempt,
        "correlationId": "corr-1",
        "run": "run-1",
        "channel": "LINKEDIN",
        "assetKind": "IMAGE",
        "input": {"prompt": "Test image", "format": "png"},
    }


class FailingProvider:
    def generate(self, task, timeout_seconds):
        raise TimeoutError("Simulated provider timeout")


class ConsumerRetryTests(unittest.TestCase):

    def setUp(self):
        self.channel = Mock()
        self.publisher = Mock()

        self.worker = MediaWorker(
            channel=self.channel,
            provider=FailingProvider(),
            file_client=Mock(),
            publisher=self.publisher,
        )

        self.method = SimpleNamespace(delivery_tag=123)

    def deliver(self, attempt):
        payload = sample(attempt)
        body = json.dumps(payload).encode("utf-8")

        self.worker.on_message(
            self.channel,
            self.method,
            None,
            body,
        )

    def test_attempt_1_schedules_10s_retry_without_failed_event(self):
        self.deliver(1)

        self.publisher.publish_retry.assert_called_once()
        retry_payload, delay = self.publisher.publish_retry.call_args.args

        self.assertEqual(retry_payload["attempt"], 2)
        self.assertEqual(delay, "10s")

        events = [
            call.args[0]
            for call in self.publisher.publish_event.call_args_list
        ]
        self.assertEqual(
            [event["messageType"] for event in events],
            ["campaign.task.started"],
        )

        self.channel.basic_ack.assert_called_once_with(delivery_tag=123)

    def test_attempt_2_schedules_60s_retry(self):
        self.deliver(2)

        retry_payload, delay = self.publisher.publish_retry.call_args.args
        self.assertEqual(retry_payload["attempt"], 3)
        self.assertEqual(delay, "60s")

    def test_attempt_3_schedules_300s_retry(self):
        self.deliver(3)

        retry_payload, delay = self.publisher.publish_retry.call_args.args
        self.assertEqual(retry_payload["attempt"], 4)
        self.assertEqual(delay, "300s")

    def test_attempt_4_publishes_terminal_failure(self):
        self.deliver(4)

        self.publisher.publish_retry.assert_not_called()

        events = [
            call.args[0]
            for call in self.publisher.publish_event.call_args_list
        ]

        self.assertEqual(len(events), 2)
        failure = events[-1]

        self.assertEqual(
            failure["messageType"],
            "campaign.task.failed",
        )
        self.assertTrue(failure["error"]["retryable"])
        self.assertTrue(failure["error"]["retriesExhausted"])
        self.assertNotIn("nextAttempt", failure)

        self.channel.basic_ack.assert_called_once_with(delivery_tag=123)


if __name__ == "__main__":
    unittest.main()
