import json
import pika
from src.config.settings import settings

def publish_result(channel, result: dict) -> None:
    body = json.dumps(result, separators=(",", ":"), ensure_ascii=False).encode("utf-8")
    properties = pika.BasicProperties(
        content_type="application/json",
        delivery_mode=2,
        message_id=str(result.get("messageId", "")),
        correlation_id=str(result.get("correlationId", "")),
    )
    channel.basic_publish(
        exchange=settings.results_exchange,
        routing_key=settings.results_routing_key,
        body=body,
        properties=properties,
        mandatory=True,
    )
