import asyncio

import httpx
import pytest
import structlog

from app.clients.auth import AuthClient, BrandProfile
from app.clients.base import InternalServiceError
from app.clients.guidelines import GuidelinesClient
from app.core.errors import NotFoundError, ServiceUnavailableError

PROFILE = {
    "companyId": "co_1",
    "version": "brand_v3",
    "current": True,
    "name": "Acme",
    "logoFileId": "file_logo",
    "colours": ["#112233"],
    "mission": "m",
    "updatedAt": "2026-12-03T10:00:00Z",
}


def _call(client_class, handler, action):
    async def main():
        client = client_class("http://svc:8080", 2.0, 5.0, transport=httpx.MockTransport(handler))
        try:
            return await action(client)
        finally:
            await client.aclose()

    return asyncio.run(main())


def test_get_current_brand_profile() -> None:
    seen = {}

    def handler(request):
        seen["request"] = request
        return httpx.Response(200, json=PROFILE)

    async def action(client):
        with structlog.contextvars.bound_contextvars(correlation_id="cid-1"):
            return await client.get_brand_profile("co_1")

    profile = _call(AuthClient, handler, action)

    assert profile == BrandProfile("brand_v3", "Acme", "file_logo", ["#112233"])
    assert profile.is_complete
    assert seen["request"].url.path == "/internal/v1/companies/co_1/profile"
    assert "version" not in seen["request"].url.params
    assert seen["request"].headers["X-Correlation-ID"] == "cid-1"
    assert "Authorization" not in seen["request"].headers  # no user JWT on /internal


def test_get_pinned_brand_profile_sends_the_version() -> None:
    seen = {}

    def handler(request):
        seen["request"] = request
        return httpx.Response(200, json={**PROFILE, "version": "brand_v2", "current": False})

    profile = _call(AuthClient, handler, lambda c: c.get_brand_profile("co_1", "brand_v2"))

    assert seen["request"].url.params["version"] == "brand_v2"
    assert profile.version == "brand_v2"


@pytest.mark.parametrize(
    "changes",
    [{"name": None}, {"logoFileId": None}, {"colours": []}],
)
def test_incomplete_profile(changes: dict) -> None:
    def handler(request):
        return httpx.Response(200, json={**PROFILE, **changes})

    profile = _call(AuthClient, handler, lambda c: c.get_brand_profile("co_1"))

    assert not profile.is_complete


def test_profile_of_another_company_is_refused() -> None:
    def handler(request):
        return httpx.Response(200, json={**PROFILE, "companyId": "co_other"})

    with pytest.raises(InternalServiceError):
        _call(AuthClient, handler, lambda c: c.get_brand_profile("co_1"))


def test_unknown_company_is_404() -> None:
    def handler(request):
        return httpx.Response(404, json={"error": {"code": "RESOURCE_NOT_FOUND", "message": "m"}})

    with pytest.raises(NotFoundError):
        _call(AuthClient, handler, lambda c: c.get_brand_profile("co_1"))


def test_auth_timeout_is_503() -> None:
    def handler(request):
        raise httpx.ReadTimeout("timed out", request=request)

    with pytest.raises(ServiceUnavailableError) as caught:
        _call(AuthClient, handler, lambda c: c.get_brand_profile("co_1"))
    assert caught.value.message == "Auth service unavailable."


def test_get_active_guideline_versions() -> None:
    seen = {}

    def handler(request):
        seen["request"] = request
        return httpx.Response(
            200,
            json=[{"channel": "LINKEDIN", "version": "v2"}, {"channel": "WEB", "version": "v1"}],
        )

    versions = _call(GuidelinesClient, handler, lambda c: c.get_active_versions())

    assert versions == {"LINKEDIN": "v2", "WEB": "v1"}
    assert seen["request"].url.path == "/internal/v1/guidelines"


def test_invalid_guidelines_answer_is_refused() -> None:
    def handler(request):
        return httpx.Response(200, json={"unexpected": True})

    with pytest.raises(InternalServiceError):
        _call(GuidelinesClient, handler, lambda c: c.get_active_versions())


def test_guidelines_server_error_is_503() -> None:
    def handler(request):
        return httpx.Response(500, json={"error": {"code": "INTERNAL_ERROR", "message": "m"}})

    with pytest.raises(ServiceUnavailableError):
        _call(GuidelinesClient, handler, lambda c: c.get_active_versions())
