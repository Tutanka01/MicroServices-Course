from pathlib import Path

import pytest

from app.config import get_settings


@pytest.fixture(autouse=True)
def _temp_database(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    """Point every test at its own SQLite file so none touches ./data."""
    monkeypatch.setenv("DATABASE_URL", f"sqlite+aiosqlite:///{(tmp_path / 'test.db').as_posix()}")
    get_settings.cache_clear()
    yield
    get_settings.cache_clear()
