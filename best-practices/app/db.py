"""Access to the SQLite database of the service (knowledge_db)."""

import os
import sqlite3
from datetime import datetime, timezone
from pathlib import Path

# Tables of the database. "IF NOT EXISTS" makes it safe to run on every startup.
SCHEMA = """
CREATE TABLE IF NOT EXISTS guideline_versions (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    channel               TEXT    NOT NULL,
    version               TEXT    NOT NULL,
    version_number        INTEGER NOT NULL,
    rules                 TEXT    NOT NULL,
    format_specifications TEXT    NOT NULL,
    change_note           TEXT    NOT NULL,
    published_by          TEXT    NOT NULL,
    published_at          TEXT    NOT NULL,
    is_active             INTEGER NOT NULL DEFAULT 0,
    UNIQUE (channel, version)
);

-- Exactly one active version per channel: the database itself refuses a second one
CREATE UNIQUE INDEX IF NOT EXISTS one_active_version_per_channel
    ON guideline_versions (channel) WHERE is_active = 1;

-- Last thing the poller saw at each public source (one row per URL)
CREATE TABLE IF NOT EXISTS source_snapshots (
    url             TEXT PRIMARY KEY,
    channel         TEXT NOT NULL,
    content_hash    TEXT,               -- NULL until the source answers once
    last_checked_at TEXT NOT NULL,
    last_status     TEXT NOT NULL CHECK (last_status IN ('OK', 'ERROR'))
);

-- A source changed: the admin must read it and decide if a new version is needed
CREATE TABLE IF NOT EXISTS detected_changes (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    channel             TEXT NOT NULL,
    source_url          TEXT NOT NULL,
    old_hash            TEXT NOT NULL,
    new_hash            TEXT NOT NULL,
    detected_at         TEXT NOT NULL,
    status              TEXT NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'REVIEWED')),
    reviewed_in_version TEXT
);
"""


def now_utc() -> str:
    """The current time in UTC, as text: 2026-12-03T10:15:00+00:00."""
    return datetime.now(timezone.utc).isoformat(timespec="seconds")


def connect(database_path: str) -> sqlite3.Connection:
    """Open a connection to the database, creating its folder if needed."""
    Path(database_path).parent.mkdir(parents=True, exist_ok=True)
    # timeout=5: wait up to 5 s if the database is busy (architecture document)
    connection = sqlite3.connect(database_path, timeout=5)
    # Rows behave like dictionaries: row["channel"]
    connection.row_factory = sqlite3.Row
    # WAL mode: reading does not block writing (architecture document)
    connection.execute("PRAGMA journal_mode=WAL")
    return connection


def init_db(database_path: str) -> None:
    """Create the tables if they do not exist yet."""
    connection = connect(database_path)
    try:
        connection.executescript(SCHEMA)
    finally:
        connection.close()



def get_guideline(database_path: str, channel: str, version: str | None = None) -> sqlite3.Row | None:
    """Return the active version of a channel, or a pinned version if one is given."""
    connection = connect(database_path)
    try:
        if version is None:
            return connection.execute(
                "SELECT * FROM guideline_versions WHERE channel = ? AND is_active = 1",
                (channel,),
            ).fetchone()
        return connection.execute(
            "SELECT * FROM guideline_versions WHERE channel = ? AND version = ?",
            (channel, version),
        ).fetchone()
    finally:
        connection.close()

def get_active_versions(database_path: str) -> list[sqlite3.Row]:
    """Return the channel and active version of every channel."""
    connection = connect(database_path)
    try:
        return connection.execute(
            "SELECT channel, version FROM guideline_versions WHERE is_active = 1 ORDER BY channel"
        ).fetchall()
    finally:
        connection.close()


def list_versions(database_path: str, channel: str) -> list[sqlite3.Row]:
    """All the versions of a channel, newest first."""
    connection = connect(database_path)
    try:
        return connection.execute(
            "SELECT version, change_note, published_at, is_active FROM guideline_versions "
            "WHERE channel = ? ORDER BY version_number DESC",
            (channel,),
        ).fetchall()
    finally:
        connection.close()


def publish_version(
    database_path: str, channel: str, rules: str, format_specifications: str, change_note: str, published_by: str
) -> sqlite3.Row:
    """Save the next version of a channel (v2, v3...) and make it the active one.

    Old versions are never changed or deleted: a running campaign keeps its pinned version (BR5).
    """
    connection = connect(database_path)
    connection.isolation_level = None  # we open and close the transaction ourselves
    try:
        # IMMEDIATE = take the write lock now, so two publishes cannot read the same last number
        connection.execute("BEGIN IMMEDIATE")
        try:
            last_number = connection.execute(
                "SELECT MAX(version_number) FROM guideline_versions WHERE channel = ?", (channel,)
            ).fetchone()[0] or 0
            number = last_number + 1
            connection.execute(
                "UPDATE guideline_versions SET is_active = 0 WHERE channel = ? AND is_active = 1", (channel,)
            )
            connection.execute(
                "INSERT INTO guideline_versions (channel, version, version_number, rules, format_specifications, "
                "change_note, published_by, published_at, is_active) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1)",
                (
                    channel,
                    f"v{number}",
                    number,
                    rules,
                    format_specifications,
                    change_note,
                    published_by,
                    now_utc(),
                ),
            )
            # The admin has seen the source changes of this channel: they are now reviewed
            connection.execute(
                "UPDATE detected_changes SET status = 'REVIEWED', reviewed_in_version = ? "
                "WHERE channel = ? AND status = 'PENDING'",
                (f"v{number}", channel),
            )
            connection.execute("COMMIT")
        except Exception:
            connection.execute("ROLLBACK")  # all or nothing
            raise
        return connection.execute(
            "SELECT * FROM guideline_versions WHERE channel = ? AND version_number = ?", (channel, number)
        ).fetchone()
    finally:
        connection.close()


def save_source_check(database_path: str, channel: str, url: str, content_hash: str | None) -> bool:
    """Save what the poller saw at one source. content_hash=None means the source did not answer.

    Returns True when the content changed since last time (a new PENDING change was recorded).
    The first visit is only the starting point: it is never a change.
    """
    connection = connect(database_path)
    connection.isolation_level = None
    try:
        connection.execute("BEGIN IMMEDIATE")
        try:
            row = connection.execute("SELECT content_hash FROM source_snapshots WHERE url = ?", (url,)).fetchone()
            old_hash = row["content_hash"] if row else None
            checked_at = now_utc()
            changed = content_hash is not None and old_hash is not None and content_hash != old_hash
            if changed:
                connection.execute(
                    "INSERT INTO detected_changes (channel, source_url, old_hash, new_hash, detected_at) "
                    "VALUES (?, ?, ?, ?, ?)",
                    (channel, url, old_hash, content_hash, checked_at),
                )
            # On error we keep the last good hash, so the next good answer is compared with it
            connection.execute(
                "INSERT INTO source_snapshots (url, channel, content_hash, last_checked_at, last_status) "
                "VALUES (?, ?, ?, ?, ?) ON CONFLICT (url) DO UPDATE SET channel = excluded.channel, "
                "content_hash = excluded.content_hash, last_checked_at = excluded.last_checked_at, "
                "last_status = excluded.last_status",
                (url, channel, content_hash or old_hash, checked_at, "OK" if content_hash else "ERROR"),
            )
            connection.execute("COMMIT")
        except Exception:
            connection.execute("ROLLBACK")
            raise
        return changed
    finally:
        connection.close()


def list_changes(database_path: str, status: str | None = None) -> list[sqlite3.Row]:
    """The changes found by the poller, newest first. status = PENDING, REVIEWED or None for all."""
    connection = connect(database_path)
    try:
        if status is None:
            return connection.execute("SELECT * FROM detected_changes ORDER BY id DESC").fetchall()
        return connection.execute(
            "SELECT * FROM detected_changes WHERE status = ? ORDER BY id DESC", (status,)
        ).fetchall()
    finally:
        connection.close()


def database_is_ready(database_path: str) -> bool:
    """True when the database can be read and its file can be written."""
    try:
        connection = connect(database_path)
        try:
            connection.execute("SELECT 1 FROM guideline_versions LIMIT 1").fetchall()
        finally:
            connection.close()
    except (sqlite3.Error, OSError):
        return False
    return os.access(database_path, os.W_OK)
