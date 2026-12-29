
import json
import unittest
from types import SimpleNamespace
from unittest.mock import Mock

import pika

from src.messaging.consumer import MediaWorker
from src.services.file_service import FileServiceError
from src.services.media_provider import GeneratedAsset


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
        "run": 1,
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


class ConsumerFailureTests(unittest.TestCase):

    def setUp(self):
        self.channel = Mock()
        self.publisher = Mock()
        self.provider = Mock()
        self.provider.generate.return_value = GeneratedAsset(b"png", "image/png", "a.png")
        self.file_client = Mock()
        self.file_client.upload.return_value = {"fileId": "f1", "contentType": "image/png", "sizeBytes": 3}
        self.worker = MediaWorker(self.channel, self.provider, self.file_client, self.publisher)
        self.method = SimpleNamespace(delivery_tag=123)

    def deliver(self, body):
        with self.assertLogs("src.messaging.consumer") as logs:
            self.worker.on_message(self.channel, self.method, None, body)
        return logs

    def events(self):
        return [call.args[0] for call in self.publisher.publish_event.call_args_list]

    def test_failed_event_never_carries_exception_text(self):
        secret = "http://file-service:8080/internal/v1/files: stack trace"
        self.file_client.upload.side_effect = FileServiceError(secret, False)

        logs = self.deliver(json.dumps(sample()).encode())

        error = self.events()[-1]["error"]
        self.assertEqual(error["code"], "MEDIA_TASK_FAILED")
        self.assertEqual(error["message"], "The image could not be generated or saved.")
        self.assertIn(secret, "".join(logs.output))
        self.assertEqual(logs.records[0].taskId, "task-1")

    def test_unpublishable_started_event_is_retried_not_failed(self):
        self.publisher.publish_event.side_effect = pika.exceptions.NackError([])

        self.deliver(json.dumps(sample()).encode())

        self.assertEqual(self.publisher.publish_retry.call_args.args[1], "10s")
        self.assertEqual(len(self.events()), 1)  # no campaign.task.failed
        self.provider.generate.assert_not_called()
        self.channel.basic_ack.assert_called_once_with(delivery_tag=123)

    def test_unpublishable_success_event_is_retried_not_failed(self):
        self.publisher.publish_event.side_effect = [None, pika.exceptions.UnroutableError([])]

        self.deliver(json.dumps(sample()).encode())

        self.publisher.publish_retry.assert_called_once()
        self.assertEqual(len(self.events()), 2)

    def test_unparsable_bodies_are_dead_lettered(self):
        for body in (b"not json", b"\xff", b'{"run": ' + b"1" * 5000 + b"}", b"[" * 100000):
            with self.subTest(body=body[:10]):
                self.channel.reset_mock()
                self.deliver(body)
                self.channel.basic_nack.assert_called_once_with(delivery_tag=123, requeue=False)


if __name__ == "__main__":
    unittest.main()
