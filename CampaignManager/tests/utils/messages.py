"""Helpers for the result consumer tests: a fake incoming message and a temporary database."""

import asyncio
import json

from sqlalchemy.ext.asyncio import async_sessionmaker

from app.config import get_settings
from app.db.database import create_engine, init_db


class FakeIncoming:
    """Stands in for aio_pika's AbstractIncomingMessage and records how it was settled."""

    def __init__(self, body: dict | bytes, message_id: str | None = None) -> None:
        self.body = body if isinstance(body, bytes) else json.dumps(body).encode()
        self.message_id = message_id
        self.settled: str | None = None

    async def ack(self) -> None:
        self.settled = "ack"

    async def reject(self, requeue: bool = False) -> None:
        self.settled = "requeue" if requeue else "dead-letter"

    async def nack(self, requeue: bool = True) -> None:
        self.settled = "requeue" if requeue else "dead-letter"


def run_with_db(scenario):
    """Run scenario(sessionmaker) against the test's temporary database (see conftest)."""

    async def main():
        engine = create_engine(get_settings().database_url, 5000)
        try:
            await init_db(engine)
            return await scenario(async_sessionmaker(engine, expire_on_commit=False))
        finally:
            await engine.dispose()

    return asyncio.run(main())


def result(**changes) -> dict:
    """A valid campaign.task.succeeded for a brief analysis; override any field."""
    return {
        "messageId": "msg_1",
        "messageType": "campaign.task.succeeded",
        "schemaVersion": "1.0",
        "jobId": "brf_1",
        "taskId": "brf_1",
        "campaignId": "cmp_1",
        "companyId": "org_1",
        "taskType": "BRIEF_ANALYSIS",
        "run": 1,
        "attempt": 1,
        "correlationId": "corr_1",
        "occurredAt": "2026-12-03T10:30:15.420Z",
        "output": {"summary": {"summary": "Launch of X.", "keyMessages": ["Fast"]}},
        "error": None,
        **changes,
    }
