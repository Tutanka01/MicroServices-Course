import pytest
from sqlalchemy import func, select

from app.db.models import ProcessedMessage
from app.messaging import consumer as consumer_module
from app.messaging.consumer import ResultConsumer
from tests.utils.messages import FakeIncoming, result, run_with_db


class Recorder:
    def __init__(self, error: Exception | None = None) -> None:
        self.events = []
        self.error = error

    async def __call__(self, session, event) -> None:
        self.events.append(event)
        if self.error:
            raise self.error


def _consume(handler, *messages: FakeIncoming) -> int:
    """Feed the messages to a consumer; return how many processed_messages rows remain."""

    async def scenario(sessionmaker):
        consumer = ResultConsumer(sessionmaker, {"BRIEF_ANALYSIS": handler})
        for message in messages:
            await consumer.on_message(message)
        async with sessionmaker() as session:
            return await session.scalar(select(func.count()).select_from(ProcessedMessage))

    return run_with_db(scenario)


def test_a_result_is_applied_once_and_acked() -> None:
    handler = Recorder()
    message = FakeIncoming(result())

    processed = _consume(handler, message)

    assert message.settled == "ack"
    assert [event.message_id for event in handler.events] == ["msg_1"]
    assert processed == 1


def test_a_duplicate_is_acked_without_running_the_handler() -> None:
    handler = Recorder()
    first, again = FakeIncoming(result()), FakeIncoming(result())

    processed = _consume(handler, first, again)

    assert (first.settled, again.settled) == ("ack", "ack")
    assert len(handler.events) == 1
    assert processed == 1


@pytest.mark.parametrize(
    "body",
    [b"not json", result(schemaVersion="2.0"), result(messageType="campaign.task.failed")],
)
def test_an_invalid_message_goes_to_the_dead_letter_queue(body) -> None:
    handler = Recorder()
    message = FakeIncoming(body)

    processed = _consume(handler, message)

    assert message.settled == "dead-letter"
    assert handler.events == []
    assert processed == 0


def test_a_task_type_without_handler_goes_to_the_dead_letter_queue() -> None:
    handler = Recorder()
    message = FakeIncoming(result(taskType="TEXT_GENERATION"))

    _consume(handler, message)

    assert message.settled == "dead-letter"
    assert handler.events == []


def test_an_unexpected_error_requeues_and_records_nothing(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(consumer_module, "REQUEUE_DELAY_S", 0)
    message = FakeIncoming(result())

    processed = _consume(Recorder(error=RuntimeError("database is locked")), message)

    assert message.settled == "requeue"
    assert processed == 0  # rolled back, so the redelivery is applied
