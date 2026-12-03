"""Client of the Best Practices internal API: active guideline version per channel (BR5)."""

from app.clients.base import InternalServiceError, ServiceClient


class GuidelinesClient(ServiceClient):
    service_name = "Best practices service"

    async def get_active_versions(self) -> dict[str, str]:
        """Return {channel: version} for the active guidelines of every channel."""
        body = await self._send("GET", "/internal/v1/guidelines")
        try:
            return {item["channel"]: item["version"] for item in body}
        except (TypeError, KeyError) as exc:
            raise InternalServiceError("Best practices service sent an invalid answer.") from exc
