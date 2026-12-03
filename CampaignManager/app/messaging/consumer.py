"""Consumer of campaign.results: started, succeeded and failed events from every worker.

Each event is applied at most once. Its messageId goes into processed_messages in the same
transaction as the state change, so a redelivery or a duplicate publish is acked and skipped.

Ack rules (manual ack):
- applied, duplicate, or a result about something that no longer exists: ack.
- not a valid 1.x result, or a taskType with no handler: reject without requeue, so the
  broker moves it to campaign.dead-letter where it can be inspected.
- anything else (database locked, a bug): wait a moment and requeue, so no result is lost.
"""

import asyncio
from collections.abc import Awaitable, Callable

import structlog
from aio_pika.abc import AbstractIncomingMessage
from sqlalchemy.exc import IntegrityError
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from app.core.metrics import RESULTS_CONSUMED
from app.db.models import ProcessedMessage
from app.messaging.messages import InvalidMessageError, ResultEvent, parse_result

Handler = Callable[[AsyncSession, ResultEvent], Awaitable[None]]

REQUEUE_DELAY_S = 1.0

log = structlog.get_logger()


class ResultConsumer:
    def __init__(self, sessionmaker: async_sessionmaker, handlers: dict[str, Handler]) -> None:
        self._sessionmaker = sessionmaker
        self._handlers = handlers  # taskType -> handler; the handler never commits

    async def on_message(self, message: AbstractIncomingMessage) -> None:
        try:
            event = parse_result(message.body)
        except InvalidMessageError as error:
            log.warning("result_invalid", message_id=message.message_id, reason=str(error))
            RESULTS_CONSUMED.labels("invalid").inc()
            await message.reject(requeue=False)
            return

        fields = {
            "message_id": event.message_id, "type": event.message_type,
            "task_type": event.task_type, "task_id": event.task_id, "attempt": event.attempt,
        }  # fmt: skip
        with structlog.contextvars.bound_contextvars(correlation_id=event.correlation_id):
            handler = self._handlers.get(event.task_type)
            if handler is None:
                log.warning("result_without_handler", **fields)
                RESULTS_CONSUMED.labels("unhandled").inc()
                await message.reject(requeue=False)
                return
            try:
                outcome = await self._apply(handler, event)
            except Exception:
                log.exception("result_failed", **fields)
                RESULTS_CONSUMED.labels("requeued").inc()
                await asyncio.sleep(REQUEUE_DELAY_S)  # no hot loop while the cause lasts
                await message.nack(requeue=True)
                return
            log.info("result_consumed", outcome=outcome, **fields)
            RESULTS_CONSUMED.labels(outcome).inc()
            await message.ack()

    async def _apply(self, handler: Handler, event: ResultEvent) -> str:
        async with self._sessionmaker() as session:
            session.add(ProcessedMessage(message_id=event.message_id))
            try:
                await session.flush()  # a duplicate fails here, before the handler runs
            except IntegrityError:
                await session.rollback()
                return "duplicate"
            await handler(session, event)
            await session.commit()
            return "applied"
