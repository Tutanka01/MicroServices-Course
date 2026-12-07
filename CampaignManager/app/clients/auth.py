"""Client of the Auth & Company internal API: versioned brand profiles (BR5)."""

from dataclasses import dataclass

from app.clients.base import InternalServiceError, ServiceClient


@dataclass(frozen=True)
class BrandProfile:
    version: str
    name: str | None
    logo_file_id: str | None
    colours: list[str]

    @property
    def is_complete(self) -> bool:
        """BR3: a job needs a name, a logo and at least one colour."""
        return bool(self.name and self.logo_file_id and self.colours)


class AuthClient(ServiceClient):
    service_name = "Auth service"

    async def get_brand_profile(self, company_id: str, version: str | None = None) -> BrandProfile:
        """Current profile, or one pinned version. An unknown company or version raises 404."""
        params = {"version": version} if version else None
        body = await self._send(
            "GET", f"/internal/v1/companies/{company_id}/profile", params=params
        )
        if body.get("companyId") != company_id:
            raise InternalServiceError("Auth service returned the profile of another company.")
        return BrandProfile(
            version=body["version"],
            name=body.get("name"),
            logo_file_id=body.get("logoFileId"),
            colours=list(body.get("colours") or []),
        )
