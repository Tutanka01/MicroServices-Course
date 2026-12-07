import asyncio
import time

import aio_pika
import pytest
from fastapi.testclient import TestClient

from app.config import Settings
from app.main import create_app
from app.messaging.broker import QUEUES, Broker

URL = "amqp://campaign-manager:secret@rabbitmq:5672/"


class FakeQueue:
    def __init__(self, name: str) -> None:
        self.name = name
        self.callback = None

    async def consume(self, callback) -> None:
        self.callback = callback


class FakeChannel:
    def __init__(self, missing: set[str], confirms: bool) -> None:
        self.missing = missing
        self.confirms = confirms
        self.declared: list[tuple[str, bool]] = []
        self.queues: list[FakeQueue] = []
        self.prefetch = None
        self.is_closed = False

    async def declare_queue(self, name: str, passive: bool = False):
        self.declared.append((name, passive))
        if name in self.missing:
            self.is_closed = True  # a failed passive declare closes the channel (404)
            raise aio_pika.exceptions.ChannelNotFoundEntity(name)
        self.queues.append(FakeQueue(name))
        return self.queues[-1]

    async def set_qos(self, prefetch_count: int) -> None:
        self.prefetch = prefetch_count


class FakeConnection:
    def __init__(self, missing: set[str]) -> None:
        self.connected = asyncio.Event()
        self.connected.set()
        self.closed = False
        self.missing = missing
        self.channels: list[FakeChannel] = []

    @property
    def channel_(self) -> FakeChannel:
        return self.channels[0]

    @property
    def confirms(self) -> bool:
        return self.channel_.confirms

    async def channel(self, publisher_confirms: bool = True, on_return_raises: bool = False):
        self.channels.append(FakeChannel(self.missing, publisher_confirms and on_return_raises))
        return self.channels[-1]

    async def close(self) -> None:
        self.closed = True
        self.connected.clear()


@pytest.fixture
def broker_factory(monkeypatch: pytest.MonkeyPatch):
    """Patch connect_robust: fail `failures` times, then return a FakeConnection."""
    state = {"calls": 0, "connections": []}

    def install(failures: int = 0, missing: frozenset[str] = frozenset()):
        async def connect_robust(url, **kwargs):
            state["calls"] += 1
            state["kwargs"] = kwargs
            if state["calls"] <= failures:
                raise ConnectionRefusedError("broker down")
            connection = FakeConnection(set(missing))
            state["connections"].append(connection)
            return connection

        monkeypatch.setattr(aio_pika, "connect_robust", connect_robust)
        return state

    return install


def _broker() -> Broker:
    return Broker(URL, connect_timeout_s=1, reconnect_interval_s=0.01)


def test_connect_checks_every_queue_passively_on_a_confirmed_channel(broker_factory) -> None:
    state = broker_factory()
    broker = _broker()

    asyncio.run(broker.connect())

    connection = state["connections"][0]
    assert connection.confirms is True
    assert connection.channel_.declared == [(name, True) for name in QUEUES]
    assert state["kwargs"]["timeout"] == 1
    assert broker.is_ready()


def test_consumes_results_on_a_second_channel(broker_factory) -> None:
    state = broker_factory()
    broker = _broker()

    async def callback(message) -> None:
        pass

    broker.set_consumer("campaign.results", callback, prefetch_count=7)
    asyncio.run(broker.connect())

    publish_channel, consume_channel = state["connections"][0].channels
    assert publish_channel.confirms is True
    assert consume_channel.confirms is False
    assert consume_channel.prefetch == 7
    assert consume_channel.declared == [("campaign.results", True)]
    assert consume_channel.queues[0].callback is callback
    assert broker.is_ready()

    consume_channel.is_closed = True
    assert not broker.is_ready()


def test_a_missing_queue_fails_and_closes_the_connection(broker_factory) -> None:
    state = broker_factory(missing=frozenset({"campaign.results"}))
    broker = _broker()

    with pytest.raises(aio_pika.exceptions.ChannelNotFoundEntity):
        asyncio.run(broker.connect())

    assert state["connections"][0].closed
    assert not broker.is_ready()


def test_retries_until_the_broker_answers(broker_factory) -> None:
    state = broker_factory(failures=2)
    broker = _broker()

    asyncio.run(asyncio.wait_for(broker.connect_until_ready(asyncio.Event()), timeout=2))

    assert state["calls"] == 3
    assert broker.is_ready()


def test_stops_retrying_when_asked(broker_factory) -> None:
    state = broker_factory(failures=10_000)
    broker = _broker()

    async def scenario():
        stop = asyncio.Event()
        task = asyncio.create_task(broker.connect_until_ready(stop))
        await asyncio.sleep(0.1)
        stop.set()
        await asyncio.wait_for(task, timeout=1)

    asyncio.run(scenario())

    assert 1 <= state["calls"] < 10
    assert not broker.is_ready()


def test_not_ready_while_reconnecting(broker_factory) -> None:
    state = broker_factory()
    broker = _broker()
    asyncio.run(broker.connect())

    state["connections"][0].connected.clear()  # aio-pika clears it while it reconnects

    assert not broker.is_ready()


def test_logs_never_show_the_password() -> None:
    assert _broker().host == "rabbitmq:5672"


def _wait_for_ready(client: TestClient, expected: int) -> dict:
    deadline = time.monotonic() + 2
    while True:
        response = client.get("/health/ready")
        if response.status_code == expected or time.monotonic() > deadline:
            return response.json()
        time.sleep(0.02)


def test_ready_once_the_broker_is_connected(broker_factory) -> None:
    state = broker_factory(failures=1)
    app = create_app(Settings(rabbitmq_url=URL, rabbitmq_reconnect_interval_s=0.01))
    with TestClient(app) as client:
        body = _wait_for_ready(client, 200)

    assert body["checks"] == {"database": "ok", "rabbitmq": "ok"}
    assert state["connections"][0].closed  # closed on shutdown


def test_not_ready_while_the_broker_is_down(broker_factory) -> None:
    broker_factory(failures=10_000)
    app = create_app(Settings(rabbitmq_url=URL, rabbitmq_reconnect_interval_s=0.01))
    with TestClient(app) as client:
        response = client.get("/health/ready")
        live = client.get("/health/live")

    assert response.status_code == 503
    assert response.json()["checks"]["rabbitmq"] == "failed"
    assert live.status_code == 200  # the API keeps running
    assert app.state.broker_task.done()


def test_without_a_url_messaging_is_off() -> None:
    app = create_app(Settings(rabbitmq_url=""))
    with TestClient(app) as client:
        body = client.get("/health/ready").json()

    assert app.state.broker is None
    assert "rabbitmq" not in body["checks"]
