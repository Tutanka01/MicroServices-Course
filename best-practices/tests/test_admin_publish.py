"""Tests for PUT /api/v1/admin/guidelines/{channel} and the version history."""

import json
import threading

import pytest

from app.db import connect, init_db, publish_version
from app.seed import seed_initial_guidelines

URL = "/api/v1/admin/guidelines/LINKEDIN"
NEW_VERSION = {
    "rules": ["Use a professional tone.", "End with a question to start a conversation."],
    "formatSpecifications": {"POST": {"maxChars": 2800, "maxHashtags": 3}},
    "changeNote": "LinkedIn now cuts posts at 2800 characters in the feed.",
}


@pytest.fixture
def admin_headers(make_token):
    return {"Authorization": f"Bearer {make_token(role='platform_admin')}"}


def test_admin_publishes_v2_and_it_becomes_active(client, admin_headers, auth_headers):
    response = client.put(URL, json=NEW_VERSION, headers=admin_headers)

    assert response.status_code == 200
    body = response.json()
    assert (body["channel"], body["version"], body["active"]) == ("LINKEDIN", "v2", True)
    assert body["formatSpecifications"] == {"POST": {"maxChars": 2800, "maxHashtags": 3}}
    assert body["changeNote"] == NEW_VERSION["changeNote"]
    active = client.get("/api/v1/guidelines/LINKEDIN", headers=auth_headers).json()
    assert active["version"] == "v2"


def test_v1_stays_readable_and_unchanged(client, admin_headers, auth_headers):
    before = client.get("/api/v1/guidelines/LINKEDIN?version=v1", headers=auth_headers).json()

    client.put(URL, json=NEW_VERSION, headers=admin_headers)

    after = client.get("/api/v1/guidelines/LINKEDIN?version=v1", headers=auth_headers).json()
    assert after == {**before, "active": False}  # same content, only no longer active


def test_other_channels_are_not_touched(client, admin_headers, auth_headers):
    client.put(URL, json=NEW_VERSION, headers=admin_headers)

    assert client.get("/api/v1/guidelines/WEB", headers=auth_headers).json()["version"] == "v1"


def test_history_lists_versions_newest_first(client, admin_headers, auth_headers):
    client.put(URL, json=NEW_VERSION, headers=admin_headers)
    client.put(URL, json={**NEW_VERSION, "changeNote": "Third version."}, headers=admin_headers)

    response = client.get("/api/v1/guidelines/LINKEDIN/versions", headers=auth_headers)

    assert response.status_code == 200
    assert [(v["version"], v["active"]) for v in response.json()] == [("v3", True), ("v2", False), ("v1", False)]
    assert response.json()[0]["changeNote"] == "Third version."


def test_marketing_user_cannot_publish(client, auth_headers):
    response = client.put(URL, json=NEW_VERSION, headers=auth_headers)

    assert response.status_code == 403
    assert response.json()["error"]["code"] == "INSUFFICIENT_ROLE"


def test_publish_without_token_returns_401(client):
    assert client.put(URL, json=NEW_VERSION).status_code == 401


def test_asset_of_another_channel_returns_400(client, admin_headers):
    body = {**NEW_VERSION, "formatSpecifications": {"VIDEO_SCRIPT": {"maxWords": 300}}}  # that is TikTok

    response = client.put(URL, json=body, headers=admin_headers)

    assert response.status_code == 400
    assert "VIDEO_SCRIPT" in response.json()["error"]["message"]


@pytest.mark.parametrize(
    "changes",
    [
        {"rules": []},
        {"rules": ["   "]},
        {"rules": "Use a professional tone."},  # a text, not a list
        {"changeNote": ""},
        {"formatSpecifications": {"POST": {"maxLength": 100}}},  # unknown limit
        {"formatSpecifications": {"STORY": {"maxChars": 100}}},  # unknown asset
        {"formatSpecifications": {"POST": {"maxChars": 0}}},
        {"publishedBy": "someone-else"},  # the publisher comes from the token, never from the body
    ],
)
def test_invalid_body_returns_400_and_publishes_nothing(client, admin_headers, auth_headers, changes):
    response = client.put(URL, json={**NEW_VERSION, **changes}, headers=admin_headers)

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"
    assert client.get("/api/v1/guidelines/LINKEDIN", headers=auth_headers).json()["version"] == "v1"


def test_two_publishes_at_the_same_time_get_different_numbers(tmp_path):
    database_path = str(tmp_path / "race.sqlite3")
    init_db(database_path)
    seed_initial_guidelines(database_path)

    def publish(note):
        publish_version(database_path, "WEB", json.dumps(["Rule."]), json.dumps({}), note, "admin")

    threads = [threading.Thread(target=publish, args=(f"note {n}",)) for n in range(5)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()

    connection = connect(database_path)
    versions = [row[0] for row in connection.execute(
        "SELECT version FROM guideline_versions WHERE channel = 'WEB' ORDER BY version_number")]
    active = connection.execute("SELECT COUNT(*) FROM guideline_versions WHERE channel = 'WEB' AND is_active = 1")
    active_count = active.fetchone()[0]
    connection.close()
    assert versions == ["v1", "v2", "v3", "v4", "v5", "v6"]
    assert active_count == 1
