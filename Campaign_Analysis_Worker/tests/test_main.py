import asyncio

import pytest

from src.main import beat, run


def test_heartbeat_touches_the_file_until_cancelled(tmp_path):
    path = tmp_path / "heartbeat"

    async def scenario():
        task = asyncio.create_task(beat(path, interval_seconds=0.01))
        await asyncio.sleep(0.03)
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task

    asyncio.run(scenario())
    assert path.exists()


def test_rabbitmq_url_is_required(monkeypatch):
    monkeypatch.delenv("RABBITMQ_URL", raising=False)
    with pytest.raises(SystemExit, match="RABBITMQ_URL is not set"):
        asyncio.run(run())
