import asyncio
import re
import sqlite3

from fastapi.testclient import TestClient
from sqlalchemy import text
from sqlalchemy.engine import make_url

from app.db.database import create_engine
from app.db.models import new_id
from app.main import create_app


def _query(url: str, sql: str) -> list:
    connection = sqlite3.connect(make_url(url).database)
    try:
        return connection.execute(sql).fetchall()
    finally:  # Windows keeps the file locked until the connection is closed
        connection.close()


def test_tables_are_created_in_wal_mode() -> None:
    app = create_app()
    with TestClient(app):
        url = app.state.settings.database_url
        tables = {row[0] for row in _query(url, "SELECT name FROM sqlite_master")}
        journal_mode = _query(url, "PRAGMA journal_mode")[0][0]

    assert {
        "campaigns",
        "briefs",
        "jobs",
        "tasks",
        "idempotency_keys",
        "upload_events",
        "processed_messages",
    } <= tables
    assert journal_mode == "wal"


def test_every_connection_sets_foreign_keys_and_busy_timeout() -> None:
    async def read_pragmas(url: str) -> tuple:
        engine = create_engine(url, 5000)
        try:
            async with engine.connect() as connection:
                foreign_keys = (await connection.execute(text("PRAGMA foreign_keys"))).scalar()
                busy_timeout = (await connection.execute(text("PRAGMA busy_timeout"))).scalar()
            return foreign_keys, busy_timeout
        finally:
            await engine.dispose()

    url = create_app().state.settings.database_url

    assert asyncio.run(read_pragmas(url)) == (1, 5000)


def test_ready_checks_database_and_leaves_no_row() -> None:
    app = create_app()
    with TestClient(app) as client:
        response = client.get("/health/ready")
        rows = _query(app.state.settings.database_url, "SELECT * FROM processed_messages")

    assert response.status_code == 200
    assert response.json()["checks"] == {"database": "ok"}
    assert rows == []


def test_new_id_has_prefix_and_uuid_hex() -> None:
    assert re.fullmatch(r"cmp_[0-9a-f]{32}", new_id("cmp"))
