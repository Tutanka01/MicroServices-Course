"""Tests for the initial v1 guidelines."""

import json

from app.db import connect, init_db
from app.seed import INITIAL_GUIDELINES, seed_initial_guidelines


def create_empty_database(tmp_path) -> str:
    database_path = str(tmp_path / "test.sqlite3")
    init_db(database_path)
    return database_path


def test_seed_creates_an_active_v1_for_every_channel(tmp_path):
    database_path = create_empty_database(tmp_path)

    seed_initial_guidelines(database_path)

    connection = connect(database_path)
    rows = connection.execute(
        "SELECT channel, version, is_active, rules FROM guideline_versions ORDER BY channel"
    ).fetchall()
    connection.close()
    assert [row["channel"] for row in rows] == ["INSTAGRAM", "LINKEDIN", "TIKTOK", "WEB"]
    for row in rows:
        assert row["version"] == "v1"
        assert row["is_active"] == 1
        assert json.loads(row["rules"]) == INITIAL_GUIDELINES[row["channel"]]["rules"]


def test_running_the_seed_twice_does_not_duplicate_versions(tmp_path):
    database_path = create_empty_database(tmp_path)

    seed_initial_guidelines(database_path)
    seed_initial_guidelines(database_path)

    connection = connect(database_path)
    total = connection.execute("SELECT COUNT(*) FROM guideline_versions").fetchone()[0]
    connection.close()
    assert total == 4