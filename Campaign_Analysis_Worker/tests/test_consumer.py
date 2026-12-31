import asyncio
import json
from pathlib import Path
from unittest.mock import AsyncMock

import httpx
import jsonschema
import pytest

from src.consumer import AnalysisConsumer
from src.file_service_client import FileServiceClient

CONTRACTS = Path(__file__).parent.parent / "contracts"
TASK = json.loads((CONTRACTS / "campaign.analysis.requested.example.json").read_text())
ANALYSIS = {"summary": "A bottle launch.", "keyMessages": ["Cold for 36 hours"]}


class Message:
    def __init__(self, body: bytes) -> None:
        self.body = body
        self.headers: dict = {}
        self.ack = AsyncMock()
        self.nack = AsyncMock()
        self.reject = AsyncMock()


def consume(body, *, brief: httpx.Response | None = None, llm_error: Exception | None = None):
    """Run one message; return it with the published results and retries."""
    response = brief or httpx.Response(200, text="The brief.", headers={"content-type": "text/plain"})
    llm = AsyncMock()
    llm.analyze_brief.return_value = ANALYSIS
    llm.analyze_brief.side_effect = llm_error
    message = Message(body if isinstance(body, bytes) else json.dumps(body).encode())

    async def run():
        files = FileServiceClient(
            "http://files", transport=httpx.MockTransport(lambda request: response)
        )
        consumer = AnalysisConsumer("amqp://unused", llm, files)
        consumer._results_exchange = AsyncMock()
        consumer._retry_exchange = AsyncMock()
        await consumer._on_message(message)
        await files.close()
        return consumer

    consumer = asyncio.run(run())
    results = [
        json.loads(call.args[0].body)
        for call in consumer._results_exchange.publish.await_args_list
    ]
    retries = [call.args[0] for call in consumer._retry_exchange.publish.await_args_list]
    return message, results, retries


def test_success_publishes_started_and_succeeded_then_acks():
    message, results, retries = consume(TASK)

    assert [event["messageType"] for event in results] == [
        "campaign.task.started",
        "campaign.task.succeeded",
    ]
    schema = json.loads((CONTRACTS / "campaign.task.succeeded.schema.json").read_text())
    jsonschema.validate(results[1], schema)
    assert retries == []
    message.ack.assert_awaited_once()
    message.nack.assert_not_awaited()


@pytest.mark.parametrize(("attempt", "delay"), [(1, "10s"), (2, "60s"), (3, "300s")])
def test_retryable_failure_is_scheduled(attempt, delay):
    message, results, retries = consume(
        {**TASK, "attempt": attempt}, llm_error=httpx.ConnectError("down")
    )

    assert [event["messageType"] for event in results] == ["campaign.task.started"]
    assert retries[0].headers == {"retry-delay": delay, "attempt": attempt + 1}
    assert json.loads(retries[0].body)["attempt"] == attempt + 1
    message.ack.assert_awaited_once()


def test_retries_exhausted():
    message, results, retries = consume(
        {**TASK, "attempt": 4}, llm_error=httpx.ConnectError("down")
    )

    assert results[-1]["messageType"] == "campaign.task.failed"
    assert results[-1]["error"]["code"] == "DEPENDENCY_UNAVAILABLE"
    assert results[-1]["error"]["retriesExhausted"] is True
    assert retries == []
    message.nack.assert_awaited_once_with(requeue=False)


def test_unreadable_brief_fails_without_retry():
    brief = httpx.Response(200, content=b"junk", headers={"content-type": "application/pdf"})
    message, results, retries = consume(TASK, brief=brief)

    assert results[-1]["messageType"] == "campaign.task.failed"
    assert results[-1]["error"] == {
        "code": "INPUT_UNREADABLE",
        "message": "This file is damaged or password-protected and cannot be read.",
        "retryable": False,
        "retriesExhausted": False,
    }
    assert retries == []
    message.nack.assert_awaited_once_with(requeue=False)


@pytest.mark.parametrize(
    "body",
    [b"not json", b"\xff", b"[]", b"5", b'"text"', b"null", b"[" * 100_000],
    ids=["text", "bytes", "list", "number", "string", "null", "deeply-nested"],
)
def test_message_that_is_not_an_object_is_dead_lettered(body):
    message, results, retries = consume(body)

    message.reject.assert_awaited_once_with(requeue=False)
    assert results == [] and retries == []


@pytest.mark.parametrize("field", ["attempt", "run"])
def test_infinite_number_does_not_block_the_queue(field):
    body = json.dumps({**TASK, field: "X"}).replace('"X"', "1e999").encode()
    message, results, _ = consume(body)

    assert results[-1][field] == 1
    message.ack.assert_awaited_once()


def test_missing_brief_file_id():
    message, results, retries = consume({**TASK, "input": []})

    assert results[-1]["error"]["code"] == "INVALID_MESSAGE"
    assert retries == []
    message.nack.assert_awaited_once_with(requeue=False)
