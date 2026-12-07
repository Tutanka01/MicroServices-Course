"""Publish with publisher confirms (ADR-04).

A message counts as sent only when the broker acks it. Anything else raises
ServiceUnavailableError (503 with Retry-After), so the caller keeps its transaction uncommitted
or retries later:
- broker not connected (or messaging off),
- nack: the queue is full (x-max-length with x-overflow reject-publish),
- return: no queue took the message (mandatory),
- no confirmation before the timeout, or the channel closed.

A lost confirmation does not prove the message was lost, so a retry can send it twice.
Consumers drop duplicates by messageId.
"""

import aio_pika
import aiormq
import structlog
from pamqp.commands import Basic

from app.core.errors import ServiceUnavailableError
from app.messaging.broker import Broker
from app.messaging.messages import Outgoing

RETRY_AFTER_S = 5

log = structlog.get_logger()


def _unavailable() -> ServiceUnavailableError:
    return ServiceUnavailableError("Message broker unavailable.", RETRY_AFTER_S)


async def publish(broker: Broker | None, queue: str, message: Outgoing, timeout_s: float) -> None:
    """Publish `message` to `queue` through the default exchange and wait for the ack."""
    if broker is None or broker.channel is None or not broker.is_ready():
        raise _unavailable()
    amqp_message = aio_pika.Message(
        body=message.to_body(),
        content_type="application/json",
        content_encoding="utf-8",
        delivery_mode=aio_pika.DeliveryMode.PERSISTENT,
        message_id=message.message_id,
        correlation_id=message.correlation_id,
        type=message.message_type,
    )
    fields = {"queue": queue, "message_id": message.message_id, "type": message.message_type}
    try:
        confirmation = await broker.channel.default_exchange.publish(
            amqp_message, routing_key=queue, mandatory=True, timeout=timeout_s
        )
    except (TimeoutError, aiormq.exceptions.AMQPError, RuntimeError, ConnectionError) as error:
        # DeliveryError is a nack, PublishError a return; RuntimeError covers a closed channel.
        log.warning("publish_failed", **fields, error=type(error).__name__)
        raise _unavailable() from None
    if not isinstance(confirmation, Basic.Ack):
        log.warning("publish_not_acked", **fields, confirmation=type(confirmation).__name__)
        raise _unavailable()
    log.info("message_published", **fields)
