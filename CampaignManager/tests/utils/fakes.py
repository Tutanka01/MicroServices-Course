"""Fake internal clients for the job tests: no network, configurable answers."""

from app.clients.auth import BrandProfile

COMPLETE = BrandProfile("brand_v3", "Acme", "file_logo", ["#112233"])
SUMMARY = {"summary": "Launch of product X", "objectives": ["awareness"]}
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
