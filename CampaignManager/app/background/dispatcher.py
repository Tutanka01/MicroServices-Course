"""Dispatch loop: start queued jobs and publish their tasks.

Runs every `dispatch_interval_s`, or at once when `wake` is set (a job was just created).
Does nothing while the broker is down, so no job is started without its messages.
"""

import asyncio
import contextlib

import structlog
from sqlalchemy.ext.asyncio import async_sessionmaker

from app.config import Settings
from app.messaging.broker import Broker
from app.services import dispatch_service

log = structlog.get_logger()


async def dispatch_once(
    sessionmaker: async_sessionmaker, broker: Broker, settings: Settings
) -> int:
    """One pass; returns the number of tasks published."""
    if not broker.is_ready():
        return 0
    async with sessionmaker() as session:
        await dispatch_service.start_queued_jobs(session, settings.max_running_jobs_per_company)
    return await dispatch_service.dispatch_pending_tasks(
        sessionmaker, broker, settings.rabbitmq_publish_timeout_s, settings.dispatch_batch_size
    )


async def dispatch_loop(
    sessionmaker: async_sessionmaker,
    broker: Broker,
    settings: Settings,
    stop: asyncio.Event,
    wake: asyncio.Event,
) -> None:
    """A failed pass is logged and retried at the next one: dispatch never stops the service."""
    while not stop.is_set():
        try:
            published = await dispatch_once(sessionmaker, broker, settings)
            if published:
                log.info("tasks_dispatched", count=published)
        except Exception:
            log.exception("dispatch_failed")
        wake.clear()
        with contextlib.suppress(TimeoutError):
            await asyncio.wait_for(_first(stop, wake), timeout=settings.dispatch_interval_s)


async def _first(*events: asyncio.Event) -> None:
    """Return as soon as one of the events is set."""
    waiters = [asyncio.create_task(event.wait()) for event in events]
    try:
        await asyncio.wait(waiters, return_when=asyncio.FIRST_COMPLETED)
    finally:
        for waiter in waiters:
            waiter.cancel()
