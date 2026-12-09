import asyncio
from datetime import timedelta

import pytest
from fastapi.testclient import TestClient
from sqlalchemy import func, select
from sqlalchemy.ext.asyncio import async_sessionmaker

from app.background import maintenance
from app.config import Settings, get_settings
from app.db.database import create_engine, init_db
from app.db.models import IdempotencyKey, ProcessedMessage, UploadEvent, utcnow
from app.main import create_app


def _run(scenario):
    """Run scenario(sessionmaker) against a fresh temporary database."""

    async def main():
        engine = create_engine(get_settings().database_url, 5000)
        try:
            await init_db(engine)
            return await scenario(async_sessionmaker(engine, expire_on_commit=False))
        finally:
            await engine.dispose()

    return asyncio.run(main())


async def _count(session, model) -> int:
    return await session.scalar(select(func.count()).select_from(model))


def test_purge_removes_only_expired_rows() -> None:
    settings = Settings(idempotency_key_ttl_hours=24, processed_message_ttl_days=7)
    now = utcnow()

    async def scenario(sessionmaker):
        async with sessionmaker() as session:
            session.add_all(
                [
                    IdempotencyKey(
                        company_id="co", key="old", request_hash="h",
                        created_at=now - timedelta(hours=25),
                    ),
                    IdempotencyKey(
                        company_id="co", key="new", request_hash="h",
                        created_at=now - timedelta(hours=23),
                    ),
                    UploadEvent(company_id="co", created_at=now - timedelta(minutes=61)),
                    UploadEvent(company_id="co", created_at=now - timedelta(minutes=59)),
                    ProcessedMessage(message_id="old", processed_at=now - timedelta(days=8)),
                    ProcessedMessage(message_id="new", processed_at=now - timedelta(days=6)),
                ]
            )  # fmt: skip
            await session.commit()
            removed = await maintenance.purge_expired(session, settings, now)
            left = [
                await _count(session, model)
                for model in (IdempotencyKey, UploadEvent, ProcessedMessage)
            ]
            keys = await session.scalars(select(IdempotencyKey.key))
            return removed, left, list(keys)

    removed, left, keys = _run(scenario)

    assert removed == {"idempotency_keys": 1, "upload_events": 1, "processed_messages": 1}
    assert left == [1, 1, 1]
    assert keys == ["new"]


def test_loop_purges_every_interval_until_stopped(monkeypatch: pytest.MonkeyPatch) -> None:
    calls = []

    async def fake_purge(session, settings, now=None):
        calls.append(1)
        return {}

    monkeypatch.setattr(maintenance, "purge_expired", fake_purge)

    async def scenario(sessionmaker):
        stop = asyncio.Event()
        task = asyncio.create_task(
            maintenance.maintenance_loop(sessionmaker, Settings(maintenance_interval_s=1), stop)
        )
        await asyncio.sleep(2.5)
        stop.set()
        await asyncio.wait_for(task, timeout=2)

    _run(scenario)

    assert len(calls) == 2


def test_a_failed_run_does_not_stop_the_loop(monkeypatch: pytest.MonkeyPatch) -> None:
    calls = []

    async def failing_purge(session, settings, now=None):
        calls.append(1)
        raise RuntimeError("database is locked")

    monkeypatch.setattr(maintenance, "purge_expired", failing_purge)

    async def scenario(sessionmaker):
        stop = asyncio.Event()
        task = asyncio.create_task(
            maintenance.maintenance_loop(sessionmaker, Settings(maintenance_interval_s=1), stop)
        )
        await asyncio.sleep(2.5)
        stop.set()
        await asyncio.wait_for(task, timeout=2)
        return task

    task = _run(scenario)

    assert len(calls) == 2
    assert task.exception() is None


def test_app_starts_and_stops_the_loop() -> None:
    app = create_app()
    with TestClient(app):
        task = app.state.maintenance_task
        assert not task.done()

    assert task.done()
    assert task.exception() is None
