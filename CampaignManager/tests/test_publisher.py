import asyncio
import json
from types import SimpleNamespace

import aio_pika
import aiormq
import pytest
from pamqp.commands import Basic

from app.core.errors import ServiceUnavailableError
from app.messaging.messages import AnalysisInput, AnalysisRequested
from app.messaging.publisher import RETRY_AFTER_S, publish

MESSAGE = AnalysisRequested(
    job_id="job_1", task_id="tsk_1", campaign_id="cmp_1", company_id="org_1", run=1, attempt=1,
    correlation_id="corr_1", input=AnalysisInput(brief_file_id="fil_1"),
)  # fmt: skip


class FakeExchange:
    def __init__(self, outcome) -> None:
        self.outcome = outcome
        self.calls: list[dict] = []

    async def publish(self, message, routing_key, mandatory=False, timeout=None):  # noqa: ASYNC109
        self.calls.append(
            {"message": message, "routing_key": routing_key, "mandatory": mandatory,
             "timeout": timeout}
        )  # fmt: skip
        if isinstance(self.outcome, BaseException):
            raise self.outcome
        return self.outcome


class FakeChannel:
    def __init__(self, outcome) -> None:
        self.default_exchange = FakeExchange(outcome)


class FakeBroker:
    def __init__(self, outcome=None, ready: bool = True) -> None:
        self.channel = FakeChannel(Basic.Ack() if outcome is None else outcome)
        self.ready = ready

    def is_ready(self) -> bool:
        return self.ready


def _publish(broker) -> None:
    asyncio.run(publish(broker, "campaign.analysis", MESSAGE, timeout_s=3))


def test_publishes_a_persistent_mandatory_json_message() -> None:
    broker = FakeBroker()

    _publish(broker)

    [call] = broker.channel.default_exchange.calls
    message = call["message"]
    assert call["routing_key"] == "campaign.analysis"
    assert call["mandatory"] is True
    assert call["timeout"] == 3
    assert message.delivery_mode == aio_pika.DeliveryMode.PERSISTENT
    assert message.content_type == "application/json"
    assert message.message_id == MESSAGE.message_id
    assert message.correlation_id == "corr_1"
    assert message.type == "campaign.analysis.requested"
    assert json.loads(message.body)["messageId"] == MESSAGE.message_id


@pytest.mark.parametrize(
    "outcome",
    [
        aiormq.exceptions.DeliveryError(None, Basic.Nack()),  # queue full (reject-publish)
        aiormq.exceptions.PublishError(
            SimpleNamespace(delivery=Basic.Return()), Basic.Return()
        ),  # no queue took it
        TimeoutError(),  # no confirmation in time
        aiormq.exceptions.ChannelInvalidStateError("closed"),
        aiormq.exceptions.ConnectionClosed(320, "shutdown"),
        Basic.Nack(),  # a non-ack confirmation that was not raised
    ],
)
def test_anything_but_an_ack_is_a_503(outcome) -> None:
    with pytest.raises(ServiceUnavailableError) as raised:
        _publish(FakeBroker(outcome))

    assert raised.value.headers == {"Retry-After": str(RETRY_AFTER_S)}


def test_nothing_is_sent_while_the_broker_is_down() -> None:
    broker = FakeBroker(ready=False)

    with pytest.raises(ServiceUnavailableError):
        _publish(broker)

    assert broker.channel.default_exchange.calls == []


def test_messaging_off_is_a_503() -> None:
    with pytest.raises(ServiceUnavailableError):
        _publish(None)
