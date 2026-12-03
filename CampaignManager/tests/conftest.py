from pathlib import Path

import pytest

from app.config import get_settings


@pytest.fixture(autouse=True)
def _temp_database(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    """Point every test at its own SQLite file so none touches ./data, and turn messaging off."""
    monkeypatch.setenv("DATABASE_URL", f"sqlite+aiosqlite:///{(tmp_path / 'test.db').as_posix()}")
    monkeypatch.setenv("RABBITMQ_URL", "")  # no broker in unit tests; test_broker.py fakes it
    get_settings.cache_clear()
    yield
    get_settings.cache_clear()
