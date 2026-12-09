"""Access to the SQLite database of the service (auth_db)."""

import json
import sqlite3
import uuid
from datetime import datetime, timezone
from pathlib import Path

# Reserved fictitious company of the platform administrators (JWT contract)
PLATFORM_COMPANY_ID = "00000000-0000-0000-0000-000000000000"
PLATFORM_COMPANY_NAME = "Brightfield Platform"

# Tables of the database. "IF NOT EXISTS" makes it safe to run on every startup.
SCHEMA = """
CREATE TABLE IF NOT EXISTS companies (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
    id            TEXT PRIMARY KEY,
    company_id    TEXT NOT NULL REFERENCES companies (id),
    email         TEXT NOT NULL UNIQUE COLLATE NOCASE,
    full_name     TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    role          TEXT NOT NULL CHECK (role IN ('marketing_user', 'platform_admin')),
    created_at    TEXT NOT NULL,
    -- Administrators belong to the platform company, and only they do
    CHECK ((role = 'platform_admin') = (company_id = '00000000-0000-0000-0000-000000000000'))
);

CREATE TABLE IF NOT EXISTS brand_profile_versions (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    company_id     TEXT    NOT NULL REFERENCES companies (id),
    version        TEXT    NOT NULL,
    version_number INTEGER NOT NULL,
    name           TEXT    NOT NULL,
    logo_file_id   TEXT,
    colours        TEXT    NOT NULL,
    mission        TEXT    NOT NULL DEFAULT '',
    vision         TEXT    NOT NULL DEFAULT '',
    background     TEXT    NOT NULL DEFAULT '',
    website        TEXT    NOT NULL DEFAULT '',
    audience       TEXT    NOT NULL DEFAULT '',
    tone           TEXT    NOT NULL DEFAULT '',
    updated_by     TEXT    NOT NULL,
    created_at     TEXT    NOT NULL,
    is_current     INTEGER NOT NULL DEFAULT 0,
    UNIQUE (company_id, version)
);

-- Exactly one current brand profile per company: the database itself refuses a second one
CREATE UNIQUE INDEX IF NOT EXISTS one_current_profile_per_company
    ON brand_profile_versions (company_id) WHERE is_current = 1;
"""

# Columns added after the first release. A database created before keeps its data:
# init_db adds the missing columns, and old versions get an empty text.
ADDED_PROFILE_COLUMNS = ("website", "audience", "tone")


def now_utc() -> str:
    """Current date and time in UTC, as text (ISO 8601)."""
    return datetime.now(timezone.utc).isoformat(timespec="seconds")


def connect(database_path: str) -> sqlite3.Connection:
    """Open a connection to the database, creating its folder if needed."""
    Path(database_path).parent.mkdir(parents=True, exist_ok=True)
    # timeout=5: wait up to 5 s if the database is busy (architecture document)
    connection = sqlite3.connect(database_path, timeout=5)
    # Rows behave like dictionaries: row["email"]
    connection.row_factory = sqlite3.Row
    # WAL mode: reading does not block writing (architecture document)
    connection.execute("PRAGMA journal_mode=WAL")
    # SQLite only checks REFERENCES when this is on (it is off by default)
    connection.execute("PRAGMA foreign_keys=ON")
    return connection


def init_db(database_path: str) -> None:
    """Create the tables if needed, and the reserved platform company."""
    connection = connect(database_path)
    try:
        connection.executescript(SCHEMA)
        existing = {row["name"] for row in connection.execute("PRAGMA table_info(brand_profile_versions)")}
        for column in ADDED_PROFILE_COLUMNS:
            if column not in existing:
                connection.execute(
                    f"ALTER TABLE brand_profile_versions ADD COLUMN {column} TEXT NOT NULL DEFAULT ''"
                )
        with connection:
            connection.execute(
                "INSERT OR IGNORE INTO companies (id, name, created_at) VALUES (?, ?, ?)",
                (PLATFORM_COMPANY_ID, PLATFORM_COMPANY_NAME, now_utc()),
            )
    finally:
        connection.close()


class EmailAlreadyRegistered(Exception):
    """Raised when someone registers with an email that already has an account."""


def create_company_with_user(
    database_path: str, company_name: str, email: str, full_name: str, password_hash: str
) -> dict:
    """Create a company, its first marketing user and brand profile v1, all or nothing."""
    company_id = str(uuid.uuid4())
    user_id = str(uuid.uuid4())
    created_at = now_utc()
    connection = connect(database_path)
    try:
        with connection:
            connection.execute(
                "INSERT INTO companies (id, name, created_at) VALUES (?, ?, ?)",
                (company_id, company_name, created_at),
            )
            connection.execute(
                "INSERT INTO users (id, company_id, email, full_name, password_hash, role, created_at) "
                "VALUES (?, ?, ?, ?, ?, 'marketing_user', ?)",
                (user_id, company_id, email, full_name, password_hash, created_at),
            )
            connection.execute(
                "INSERT INTO brand_profile_versions (company_id, version, version_number, name, "
                "colours, updated_by, created_at, is_current) VALUES (?, 'brand_v1', 1, ?, '[]', ?, ?, 1)",
                (company_id, company_name, user_id, created_at),
            )
    except sqlite3.IntegrityError as error:
        if "users.email" in str(error):
            raise EmailAlreadyRegistered() from error
        raise
    finally:
        connection.close()
    return {"userId": user_id, "companyId": company_id}



def find_user_by_email(database_path: str, email: str) -> dict | None:
    """Return the user with this email (any capitalisation), or None."""
    connection = connect(database_path)
    try:
        row = connection.execute(
            "SELECT id, company_id, email, password_hash, role FROM users WHERE email = ?",
            (email,),
        ).fetchone()
    finally:
        connection.close()
    return dict(row) if row else None




def get_current_profile(database_path: str, company_id: str) -> dict | None:
    """Return the current brand profile version of a company, or None."""
    connection = connect(database_path)
    try:
        row = connection.execute(
            "SELECT company_id, version, name, logo_file_id, colours, mission, vision, background, website, audience, tone, "
            "created_at FROM brand_profile_versions WHERE company_id = ? AND is_current = 1",
            (company_id,),
        ).fetchone()
    finally:
        connection.close()
    return dict(row) if row else None




def create_profile_version(database_path: str, company_id: str, profile: dict, updated_by: str) -> dict:
    """Save a new brand profile version (brand_v2, brand_v3...) and make it the current one.

    Old versions are never changed or deleted: campaigns keep using the version they started with (BR5).
    """
    connection = connect(database_path)
    try:
        with connection:
            # Writing first locks the database, so two saves at the same time cannot get the same number
            connection.execute(
                "UPDATE brand_profile_versions SET is_current = 0 WHERE company_id = ? AND is_current = 1",
                (company_id,),
            )
            last_number = connection.execute(
                "SELECT MAX(version_number) FROM brand_profile_versions WHERE company_id = ?",
                (company_id,),
            ).fetchone()[0]
            number = last_number + 1
            connection.execute(
                "INSERT INTO brand_profile_versions (company_id, version, version_number, name, logo_file_id, "
                "colours, mission, vision, background, website, audience, tone, updated_by, created_at, is_current) "
                "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)",
                (
                    company_id,
                    f"brand_v{number}",
                    number,
                    profile["name"],
                    profile["logoFileId"],
                    json.dumps(profile["colours"]),
                    profile["mission"],
                    profile["vision"],
                    profile["background"],
                    profile["website"],
                    profile["audience"],
                    profile["tone"],
                    updated_by,
                    now_utc(),
                ),
            )
    finally:
        connection.close()
    return get_current_profile(database_path, company_id)




def get_profile_version(database_path: str, company_id: str, version: str | None) -> dict | None:
    """Return one brand profile version of a company (the current one when version is None), or None."""
    query = (
        "SELECT company_id, version, name, logo_file_id, colours, mission, vision, background, website, audience, tone, "
        "created_at, is_current FROM brand_profile_versions WHERE company_id = ? AND "
    )
    connection = connect(database_path)
    try:
        if version is None:
            row = connection.execute(query + "is_current = 1", (company_id,)).fetchone()
        else:
            row = connection.execute(query + "version = ?", (company_id, version)).fetchone()
    finally:
        connection.close()
    return dict(row) if row else None

def database_is_ready(database_path: str) -> bool:
    """True when the database file can be opened and read."""
    try:
        connection = connect(database_path)
        try:
            connection.execute("SELECT 1 FROM companies LIMIT 1").fetchall()
        finally:
            connection.close()
    except (sqlite3.Error, OSError):
        return False
    return True
