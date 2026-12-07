"""Tests for the website, audience and tone fields of the brand profile (asked by the frontend)."""

import sqlite3

import pytest

from app.db import get_current_profile, init_db

URL = "/api/v1/company/profile"
FULL_PROFILE = {
    "name": "Acme Coffee",
    "colours": ["#1a2b3c"],
    "mission": "Great coffee for everyone.",
    "vision": "A cafe in every town.",
    "background": "Founded in 2019.",
    "website": "https://acme.test/about",
    "audience": "Young professionals who work from cafes.",
    "tone": "Warm and friendly",
}


def test_new_company_starts_with_empty_fields(client, register_and_login):
    _, headers = register_and_login()

    profile = client.get(URL, headers=headers).json()

    assert (profile["website"], profile["audience"], profile["tone"]) == ("", "", "")


def test_fields_are_saved_in_a_new_version(client, register_and_login):
    _, headers = register_and_login()

    saved = client.put(URL, json=FULL_PROFILE, headers=headers).json()

    assert saved["version"] == "brand_v2"
    assert saved["website"] == "https://acme.test/about"
    assert saved["audience"] == "Young professionals who work from cafes."
    assert saved["tone"] == "Warm and friendly"
    assert client.get(URL, headers=headers).json() == saved


def test_old_version_keeps_its_old_values(client, register_and_login):
    account, headers = register_and_login()
    client.put(URL, json=FULL_PROFILE, headers=headers)
    client.put(URL, json={**FULL_PROFILE, "tone": "Bold"}, headers=headers)

    internal = f"/internal/v1/companies/{account['companyId']}/profile"
    assert client.get(internal + "?version=brand_v2").json()["tone"] == "Warm and friendly"
    assert client.get(internal).json()["tone"] == "Bold"


def test_fields_are_optional(client, register_and_login):
    _, headers = register_and_login()

    response = client.put(URL, json={"name": "Acme Coffee"}, headers=headers)

    assert response.status_code == 200
    assert (response.json()["website"], response.json()["tone"]) == ("", "")


def test_spaces_around_values_are_removed(client, register_and_login):
    _, headers = register_and_login()

    saved = client.put(URL, json={**FULL_PROFILE, "website": "  http://acme.test  ", "tone": " Calm "},
                       headers=headers).json()

    assert (saved["website"], saved["tone"]) == ("http://acme.test", "Calm")


@pytest.mark.parametrize(
    "changes",
    [
        {"website": "acme.test"},  # no http:// or https://
        {"website": "javascript:alert(1)"},
        {"website": "ftp://acme.test"},
        {"website": "https://acme test.com"},
        {"website": "https://"},
        {"website": "https://acme.test/" + "a" * 300},
        {"tone": "x" * 201},
        {"audience": "x" * 2001},
    ],
)
def test_invalid_values_return_400(client, register_and_login, changes):
    _, headers = register_and_login()

    response = client.put(URL, json={**FULL_PROFILE, **changes}, headers=headers)

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"
    assert client.get(URL, headers=headers).json()["version"] == "brand_v1"  # nothing saved


def test_database_from_before_gets_the_new_columns(tmp_path):
    database_path = str(tmp_path / "old.sqlite3")
    # The brand profile table as it was before website, audience and tone existed
    connection = sqlite3.connect(database_path)
    connection.executescript(
        """
        CREATE TABLE companies (id TEXT PRIMARY KEY, name TEXT NOT NULL, created_at TEXT NOT NULL);
        CREATE TABLE brand_profile_versions (
            id INTEGER PRIMARY KEY AUTOINCREMENT, company_id TEXT NOT NULL REFERENCES companies (id),
            version TEXT NOT NULL, version_number INTEGER NOT NULL, name TEXT NOT NULL, logo_file_id TEXT,
            colours TEXT NOT NULL, mission TEXT NOT NULL DEFAULT '', vision TEXT NOT NULL DEFAULT '',
            background TEXT NOT NULL DEFAULT '', updated_by TEXT NOT NULL, created_at TEXT NOT NULL,
            is_current INTEGER NOT NULL DEFAULT 0, UNIQUE (company_id, version));
        INSERT INTO companies VALUES ('c1', 'Old Co', '2026-12-01T00:00:00+00:00');
        INSERT INTO brand_profile_versions (company_id, version, version_number, name, colours, mission,
            updated_by, created_at, is_current)
            VALUES ('c1', 'brand_v1', 1, 'Old Co', '[]', 'Old mission', 'u1', '2026-12-01T00:00:00+00:00', 1);
        """
    )
    connection.close()

    init_db(database_path)
    init_db(database_path)  # running it again changes nothing

    profile = get_current_profile(database_path, "c1")
    assert profile["mission"] == "Old mission"  # old data kept
    assert (profile["website"], profile["audience"], profile["tone"]) == ("", "", "")
