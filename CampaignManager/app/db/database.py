"""SQLite engine (WAL) and the readiness check."""

from collections.abc import AsyncIterator, Awaitable, Callable

from fastapi import Request
from sqlalchemy import event, insert
from sqlalchemy.ext.asyncio import AsyncEngine, AsyncSession, create_async_engine

from app.db.models import Base, ProcessedMessage, utcnow


def create_engine(url: str, busy_timeout_ms: int) -> AsyncEngine:
    engine = create_async_engine(url)

    @event.listens_for(engine.sync_engine, "connect")
    def _set_pragmas(dbapi_connection, _record) -> None:
        cursor = dbapi_connection.cursor()
        cursor.execute("PRAGMA journal_mode=WAL")
        cursor.execute(f"PRAGMA busy_timeout={int(busy_timeout_ms)}")
        cursor.execute("PRAGMA foreign_keys=ON")
        cursor.close()

    return engine


async def init_db(engine: AsyncEngine) -> None:
    # shortcut: create_all never alters existing tables, so a schema change needs a
    # new DB file; upgrade to Alembic if the demo ever keeps data between versions.
    async with engine.begin() as connection:
        await connection.run_sync(Base.metadata.create_all)


async def get_session(request: Request) -> AsyncIterator[AsyncSession]:
    """FastAPI dependency: one session per request. Services commit explicitly."""
    async with request.app.state.sessionmaker() as session:
        yield session


def db_ready_check(engine: AsyncEngine) -> Callable[[], Awaitable[bool]]:
    """Readiness check that takes the write lock, then rolls back so no row remains."""

    async def check() -> bool:
        async with engine.connect() as connection:
            await connection.execute(
                insert(ProcessedMessage).values(message_id="__ready__", processed_at=utcnow())
            )
            await connection.rollback()
        return True

    return check
