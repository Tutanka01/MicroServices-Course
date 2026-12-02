"""Tests for the SQLite database setup."""

import sqlite3

import pytest

from app.db import connect, init_db

INSERT_VERSION = (
    "INSERT INTO guideline_versions (channel, version, version_number, rules, "
    "format_specifications, change_note, published_by, published_at, is_active) "
    "VALUES (?, ?, ?, '{}', '{}', 'test', 'test', '2026-12-02T00:00:00+00:00', 1)"
)


def test_init_db_creates_the_database_file(tmp_path):
    database_path = tmp_path / "data" / "test.sqlite3"

    init_db(str(database_path))

    assert database_path.exists()


def test_database_uses_wal_mode(tmp_path):
    database_path = str(tmp_path / "test.sqlite3")
    init_db(database_path)

    connection = connect(database_path)
    journal_mode = connection.execute("PRAGMA journal_mode").fetchone()[0]
    connection.close()

    assert journal_mode == "wal"


def test_only_one_active_version_per_channel(tmp_path):
    database_path = str(tmp_path / "test.sqlite3")
    init_db(database_path)
    connection = connect(database_path)
    connection.execute(INSERT_VERSION, ("LINKEDIN", "v1", 1))

    with pytest.raises(sqlite3.IntegrityError):
        connection.execute(INSERT_VERSION, ("LINKEDIN", "v2", 2))

    connection.close()