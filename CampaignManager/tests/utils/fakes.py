"""Fake internal clients and broker for the tests: no network, configurable answers."""

import json

from pamqp.commands import Basic

from app.clients.auth import BrandProfile

COMPLETE = BrandProfile("brand_v3", "Acme", "file_logo", ["#112233"])
# Contract form of output.summary, as the result consumer stores it (commit 16).
SUMMARY = {"summary": "Launch of product X", "keyMessages": ["Fast"], "objectives": ["awareness"]}
ACTIVE = {"LINKEDIN": "v2", "INSTAGRAM": "v1", "TIKTOK": "v4", "WEB": "v1"}


class FakeAuth:
    def __init__(self, profile: BrandProfile | None = COMPLETE, error: Exception | None = None):
        self.profile, self.error = profile, error

    async def get_brand_profile(self, company_id: str, version: str | None = None):
        if self.error:
            raise self.error
        return self.profile

    async def aclose(self) -> None:
        pass


class FakeGuidelines:
    def __init__(self, active: dict[str, str] = ACTIVE):
        self.active = active

    async def get_active_versions(self) -> dict[str, str]:
        return self.active

    async def aclose(self) -> None:
        pass


class FakeExchange:
    """Default exchange: records every publish and answers with `outcome` (ack by default)."""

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
    """Stands in for app.messaging.broker.Broker. Set it as app.state.broker."""

    def __init__(self, outcome=None, ready: bool = True) -> None:
        self.channel = FakeChannel(Basic.Ack() if outcome is None else outcome)
        self.ready = ready

    def is_ready(self) -> bool:
        return self.ready

    @property
    def published(self) -> list[tuple[str, dict]]:
        """(queue, decoded body) of every publish attempt."""
        return [
            (call["routing_key"], json.loads(call["message"].body))
            for call in self.channel.default_exchange.calls
        ]

    async def close(self) -> None:
        pass
