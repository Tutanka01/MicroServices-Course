"""Tests for the SQLite database setup (auth_db)."""

import sqlite3

import pytest

from app.db import PLATFORM_COMPANY_ID, connect, init_db

INSERT_COMPANY = "INSERT INTO companies (id, name, created_at) VALUES (?, ?, '2026-12-02T00:00:00+00:00')"
INSERT_USER = (
    "INSERT INTO users (id, company_id, email, full_name, password_hash, role, created_at) "
    "VALUES (?, ?, ?, 'Test User', 'not-a-real-hash', ?, '2026-12-02T00:00:00+00:00')"
)
INSERT_PROFILE = (
    "INSERT INTO brand_profile_versions (company_id, version, version_number, name, colours, "
    "updated_by, created_at, is_current) "
    "VALUES (?, ?, ?, 'Acme', '[]', 'u1', '2026-12-02T00:00:00+00:00', 1)"
)


@pytest.fixture
def connection(tmp_path):
    """An open connection to a fresh database with one client company, "c1"."""
    database_path = str(tmp_path / "test.sqlite3")
    init_db(database_path)
    test_connection = connect(database_path)
    test_connection.execute(INSERT_COMPANY, ("c1", "Acme"))
    yield test_connection
    test_connection.close()


def test_init_db_creates_the_database_file(tmp_path):
    database_path = tmp_path / "data" / "test.sqlite3"

    init_db(str(database_path))

    assert database_path.exists()


def test_database_uses_wal_mode(connection):
    assert connection.execute("PRAGMA journal_mode").fetchone()[0] == "wal"


def test_init_db_creates_the_platform_company_once(tmp_path):
    database_path = str(tmp_path / "test.sqlite3")

    init_db(database_path)
    init_db(database_path)

    test_connection = connect(database_path)
    rows = test_connection.execute("SELECT id FROM companies").fetchall()
    test_connection.close()
    assert [row["id"] for row in rows] == [PLATFORM_COMPANY_ID]


def test_marketing_user_can_be_saved(connection):
    connection.execute(INSERT_USER, ("u1", "c1", "ana@acme.test", "marketing_user"))

    assert connection.execute("SELECT COUNT(*) FROM users").fetchone()[0] == 1


def test_same_email_cannot_be_registered_twice_even_with_capitals(connection):
    connection.execute(INSERT_USER, ("u1", "c1", "ana@acme.test", "marketing_user"))

    with pytest.raises(sqlite3.IntegrityError):
        connection.execute(INSERT_USER, ("u2", "c1", "ANA@acme.test", "marketing_user"))


def test_user_must_belong_to_an_existing_company(connection):
    with pytest.raises(sqlite3.IntegrityError):
        connection.execute(INSERT_USER, ("u1", "no-such-company", "ana@acme.test", "marketing_user"))


def test_unknown_role_is_refused(connection):
    with pytest.raises(sqlite3.IntegrityError):
        connection.execute(INSERT_USER, ("u1", "c1", "ana@acme.test", "superuser"))


def test_marketing_user_cannot_belong_to_the_platform_company(connection):
    with pytest.raises(sqlite3.IntegrityError):
        connection.execute(INSERT_USER, ("u1", PLATFORM_COMPANY_ID, "ana@acme.test", "marketing_user"))


def test_platform_admin_cannot_belong_to_a_client_company(connection):
    with pytest.raises(sqlite3.IntegrityError):
        connection.execute(INSERT_USER, ("u1", "c1", "admin@acme.test", "platform_admin"))


def test_only_one_current_brand_profile_per_company(connection):
    connection.execute(INSERT_PROFILE, ("c1", "brand_v1", 1))

    with pytest.raises(sqlite3.IntegrityError):
        connection.execute(INSERT_PROFILE, ("c1", "brand_v2", 2))