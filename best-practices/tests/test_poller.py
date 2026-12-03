"""Tests for the poller of public sources and GET /api/v1/admin/guidelines/changes."""

import json
import os

import pytest
from fastapi.testclient import TestClient

from app.db import init_db, list_changes
from app.main import app
from app.poller import content_hash, load_sources, run_once, visible_text

LINKEDIN_URL = "http://mock-sources:8000/linkedin.html"
OLD_PAGE = "<html><body><h1>LinkedIn rules</h1><p>Posts up to 3000 characters.</p></body></html>"
NEW_PAGE = "<html><body><h1>LinkedIn rules</h1><p>Posts up to 2800 characters.</p></body></html>"
CHANGES_URL = "/api/v1/admin/guidelines/changes"


@pytest.fixture
def sources_file(tmp_path):
    path = tmp_path / "sources.json"
    path.write_text(json.dumps({"LINKEDIN": [LINKEDIN_URL]}), encoding="utf-8")
    return str(path)


@pytest.fixture
def database_path(tmp_path):
    path = str(tmp_path / "poller.sqlite3")
    init_db(path)
    return path


def fake_fetch(pages):
    """A fake download: returns the page of each URL, or raises the error stored for it."""

    def _fetch(url):
        page = pages[url]
        if isinstance(page, Exception):
            raise page
        return page

    return _fetch


# --- Reading the page ---


def test_visible_text_ignores_tags_scripts_styles_and_extra_spaces():
    html = "<h1>Rules</h1>\n<script>var x = 1;</script><style>p {}</style><p>  Max   3000\n chars </p>"

    assert visible_text(html) == "Rules Max 3000 chars"


def test_hash_only_changes_when_the_visible_text_changes():
    same_text_other_layout = "<html><body>\n  <h1>LinkedIn rules</h1>\n<p>Posts up to 3000 characters.</p>" \
        "<script>track()</script></body></html>"

    assert content_hash(OLD_PAGE) == content_hash(same_text_other_layout)
    assert content_hash(OLD_PAGE) != content_hash(NEW_PAGE)


# --- Reading the sources file ---


def test_load_sources_skips_wrong_entries(tmp_path):
    path = tmp_path / "sources.json"
    path.write_text(json.dumps({
        "LINKEDIN": ["https://example.test/a", "file:///etc/passwd", 42],
        "MYSPACE": ["https://example.test/b"],
        "WEB": "https://example.test/not-a-list",
    }), encoding="utf-8")

    sources = load_sources(str(path))

    assert [(s.channel.value, s.url) for s in sources] == [("LINKEDIN", "https://example.test/a")]


@pytest.mark.parametrize("content", [None, "{not json", "[1, 2]"])
def test_missing_or_broken_sources_file_gives_no_sources(tmp_path, content):
    path = tmp_path / "sources.json"
    if content is not None:
        path.write_text(content, encoding="utf-8")

    assert load_sources(str(path)) == []


def test_project_sources_files_are_valid():
    folder = os.path.join(os.path.dirname(__file__), "..", "config")
    for name in ("sources.json", "sources.local.json"):
        sources = load_sources(os.path.join(folder, name))
        assert {s.channel.value for s in sources} == {"LINKEDIN", "INSTAGRAM", "TIKTOK", "WEB"}


# --- Detecting changes ---


def test_first_visit_is_only_the_starting_point(database_path, sources_file):
    result = run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: OLD_PAGE}))

    assert (result.checked, result.changed, result.errors) == (1, 0, 0)
    assert list_changes(database_path) == []


def test_same_page_again_is_not_a_change(database_path, sources_file):
    run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: OLD_PAGE}))
    result = run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: OLD_PAGE}))

    assert result.changed == 0
    assert list_changes(database_path) == []


def test_new_text_is_saved_as_a_pending_change(database_path, sources_file):
    run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: OLD_PAGE}))
    result = run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: NEW_PAGE}))

    assert result.changed == 1
    [change] = list_changes(database_path)
    assert (change["channel"], change["source_url"], change["status"]) == ("LINKEDIN", LINKEDIN_URL, "PENDING")
    assert change["old_hash"] == content_hash(OLD_PAGE)
    assert change["new_hash"] == content_hash(NEW_PAGE)


def test_a_source_that_fails_does_not_stop_the_others(database_path, tmp_path):
    other_url = "http://mock-sources:8000/web.html"
    path = tmp_path / "two.json"
    path.write_text(json.dumps({"LINKEDIN": [LINKEDIN_URL], "WEB": [other_url]}), encoding="utf-8")

    result = run_once(database_path, str(path), fake_fetch({LINKEDIN_URL: TimeoutError(), other_url: OLD_PAGE}))

    assert (result.checked, result.changed, result.errors) == (2, 0, 1)


def test_an_error_between_two_visits_keeps_the_last_good_hash(database_path, sources_file):
    run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: OLD_PAGE}))
    run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: ConnectionError()}))
    run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: OLD_PAGE}))
    assert list_changes(database_path) == []  # the error itself is not a change

    run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: NEW_PAGE}))
    assert len(list_changes(database_path)) == 1


def test_source_that_never_answered_then_answers_is_only_the_starting_point(database_path, sources_file):
    run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: ConnectionError()}))
    run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: OLD_PAGE}))

    assert list_changes(database_path) == []


def test_database_error_is_counted_and_does_not_raise(tmp_path, sources_file):
    folder_not_file = tmp_path / "a-folder"
    folder_not_file.mkdir()

    result = run_once(str(folder_not_file), sources_file, fake_fetch({LINKEDIN_URL: OLD_PAGE}))

    assert result.errors == 1


# --- API ---


@pytest.fixture
def admin_headers(make_token):
    return {"Authorization": f"Bearer {make_token(role='platform_admin')}"}


def make_change(sources_file, old=OLD_PAGE, new=NEW_PAGE):
    database_path = os.environ["DATABASE_PATH"]
    run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: old}))
    run_once(database_path, sources_file, fake_fetch({LINKEDIN_URL: new}))


def test_admin_sees_pending_changes(client, admin_headers, sources_file):
    make_change(sources_file)

    response = client.get(CHANGES_URL, headers=admin_headers)

    assert response.status_code == 200
    [change] = response.json()
    assert change["channel"] == "LINKEDIN"
    assert change["sourceUrl"] == LINKEDIN_URL
    assert change["status"] == "PENDING"
    assert "reviewedInVersion" not in change


def test_publishing_a_version_marks_the_channel_changes_reviewed(client, admin_headers, sources_file):
    make_change(sources_file)
    body = {"rules": ["Posts up to 2800 characters."], "formatSpecifications": {"POST": {"maxChars": 2800}},
            "changeNote": "LinkedIn changed the post limit."}

    client.put("/api/v1/admin/guidelines/LINKEDIN", json=body, headers=admin_headers)

    assert client.get(f"{CHANGES_URL}?status=PENDING", headers=admin_headers).json() == []
    [reviewed] = client.get(f"{CHANGES_URL}?status=REVIEWED", headers=admin_headers).json()
    assert reviewed["reviewedInVersion"] == "v2"


def test_publishing_another_channel_keeps_the_change_pending(client, admin_headers, sources_file):
    make_change(sources_file)
    body = {"rules": ["Short blog articles."], "formatSpecifications": {}, "changeNote": "Web update."}

    client.put("/api/v1/admin/guidelines/WEB", json=body, headers=admin_headers)

    assert len(client.get(f"{CHANGES_URL}?status=PENDING", headers=admin_headers).json()) == 1


def test_marketing_user_cannot_see_changes(client, auth_headers):
    assert client.get(CHANGES_URL, headers=auth_headers).status_code == 403


def test_changes_without_token_returns_401(client):
    assert client.get(CHANGES_URL).status_code == 401


def test_unknown_status_returns_400(client, admin_headers):
    response = client.get(f"{CHANGES_URL}?status=DONE", headers=admin_headers)

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"


def test_service_starts_and_stops_with_the_poller_on(tmp_path, monkeypatch, sources_file):
    monkeypatch.setenv("DATABASE_PATH", str(tmp_path / "on.sqlite3"))
    monkeypatch.setenv("SOURCES_PATH", str(tmp_path / "missing.json"))  # nothing to download
    monkeypatch.setenv("POLLER_ENABLED", "true")

    with TestClient(app) as test_client:
        assert test_client.get("/health/live").status_code == 200
