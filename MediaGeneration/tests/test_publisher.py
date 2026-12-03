
import unittest
from unittest.mock import Mock

from src.config import settings
from src.messaging.publisher import RabbitPublisher


class PublisherTests(unittest.TestCase):

    def setUp(self):
        self.channel = Mock()
        self.publisher = RabbitPublisher(self.channel)

    def test_result_event_uses_fanout_exchange_and_empty_routing_key(self):
        event = {
            "messageId": "event-1",
            "correlationId": "corr-1",
            "messageType": "campaign.task.started",
        }

        self.publisher.publish_event(event)

        kwargs = self.channel.basic_publish.call_args.kwargs
        self.assertEqual(kwargs["exchange"], "campaign.results")
        self.assertEqual(kwargs["routing_key"], "")
        self.assertTrue(kwargs["mandatory"])

    def test_retry_uses_headers_exchange_and_correct_routing(self):
        payload = {
            "messageId": "task-1",
            "correlationId": "corr-1",
            "attempt": 2,
        }

        self.publisher.publish_retry(payload, "60s")

        kwargs = self.channel.basic_publish.call_args.kwargs
        self.assertEqual(kwargs["exchange"], "campaign.retry")
        self.assertEqual(kwargs["routing_key"], "campaign.media")
        self.assertEqual(kwargs["properties"].headers["retry-delay"], "60s")
        self.assertTrue(kwargs["mandatory"])

    def test_invalid_retry_delay_is_rejected(self):
        with self.assertRaises(ValueError):
            self.publisher.publish_retry({}, "20s")


if __name__ == "__main__":
    unittest.main()
