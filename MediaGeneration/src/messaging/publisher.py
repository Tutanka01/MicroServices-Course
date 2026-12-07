"""RabbitMQ publisher for lifecycle events and delayed retries."""
import json
import pika
from src.config import settings

class RabbitPublisher:
    def __init__(self, channel):
        self.channel = channel

    @staticmethod
    def _body(message):
        return json.dumps(message, separators=(",", ":"), ensure_ascii=False).encode("utf-8")

    def publish_event(self, event):
        properties = pika.BasicProperties(
            content_type="application/json",
            delivery_mode=2,
            message_id=str(event.get("messageId", "")),
            correlation_id=str(event.get("correlationId", "")),
        )
        self.channel.basic_publish(
            exchange=settings.results_exchange,
            routing_key=settings.results_routing_key,
            body=self._body(event),
            properties=properties,
            mandatory=True,
        )

    def publish_retry(self, payload, delay):
        if delay not in settings.retry_delays:
            raise ValueError(f"Unsupported retry delay: {delay}")
        properties = pika.BasicProperties(
            content_type="application/json",
            delivery_mode=2,
            message_id=str(payload.get("messageId", "")),
            correlation_id=str(payload.get("correlationId", "")),
            headers={"retry-delay": delay},
        )
        self.channel.basic_publish(
            exchange=settings.retry_exchange,
            routing_key=settings.retry_routing_key,
            body=self._body(payload),
            properties=properties,
            mandatory=True,
        )
