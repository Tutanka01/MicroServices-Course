import asyncio
from collections.abc import Awaitable, Callable
from datetime import timedelta

import pytest
from sqlalchemy import func, select
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from app.config import get_settings
from app.core.errors import RateLimitError
from app.db.database import create_engine, init_db
from app.db.models import UploadEvent, utcnow
from app.services.brief_service import check_upload_quota, record_upload

LIMIT = 60


def _run(scenario: Callable[[AsyncSession], Awaitable]):
    """Run a scenario against a fresh temporary database."""

    async def main():
        engine = create_engine(get_settings().database_url, 5000)
        try:
            await init_db(engine)
            async with async_sessionmaker(engine, expire_on_commit=False)() as session:
                return await scenario(session)
        finally:
            await engine.dispose()

    return asyncio.run(main())


async def _add_events(session: AsyncSession, company_id: str, count: int, age: timedelta) -> None:
    """Add count events; the oldest is `age` old and each next one is a second newer."""
    start = utcnow() - age
    session.add_all(
        UploadEvent(company_id=company_id, created_at=start + timedelta(seconds=i))
        for i in range(count)
    )
    await session.commit()


async def _count(session: AsyncSession) -> int:
    return await session.scalar(select(func.count()).select_from(UploadEvent))


def test_below_the_limit_passes() -> None:
    async def scenario(session: AsyncSession) -> None:
        await _add_events(session, "a", LIMIT - 1, timedelta(minutes=5))
        await check_upload_quota(session, "a", LIMIT)

    _run(scenario)


def test_at_the_limit_is_429_with_retry_after() -> None:
    async def scenario(session: AsyncSession) -> RateLimitError:
        await _add_events(session, "a", LIMIT, timedelta(minutes=5))
        with pytest.raises(RateLimitError) as error:
            await check_upload_quota(session, "a", LIMIT)
        return error.value

    error = _run(scenario)

    assert error.status_code == 429
    assert 1 <= int(error.headers["Retry-After"]) <= 3600


def test_retry_after_is_the_time_until_the_oldest_event_is_an_hour_old() -> None:
    async def scenario(session: AsyncSession) -> RateLimitError:
        await _add_events(session, "a", LIMIT, timedelta(minutes=50))
        with pytest.raises(RateLimitError) as error:
            await check_upload_quota(session, "a", LIMIT)
        return error.value

    error = _run(scenario)

    assert 590 <= int(error.headers["Retry-After"]) <= 600


def test_events_older_than_an_hour_do_not_count() -> None:
    async def scenario(session: AsyncSession) -> None:
        await _add_events(session, "a", LIMIT, timedelta(minutes=61))
        await check_upload_quota(session, "a", LIMIT)

    _run(scenario)


def test_another_company_is_not_affected() -> None:
    async def scenario(session: AsyncSession) -> None:
        await _add_events(session, "a", LIMIT, timedelta(minutes=5))
        with pytest.raises(RateLimitError):
            await check_upload_quota(session, "a", LIMIT)
        await check_upload_quota(session, "b", LIMIT)

    _run(scenario)


def test_a_rejected_check_records_nothing_and_record_upload_adds_one_event() -> None:
    async def scenario(session: AsyncSession) -> tuple[int, int]:
        await _add_events(session, "a", LIMIT, timedelta(minutes=5))
        with pytest.raises(RateLimitError):
            await check_upload_quota(session, "a", LIMIT)
        after_rejection = await _count(session)
        record_upload(session, "b")
        await session.commit()
        return after_rejection, await _count(session)

    assert _run(scenario) == (LIMIT, LIMIT + 1)
