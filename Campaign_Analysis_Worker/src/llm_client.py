"""
LLM HTTP client wrapped with a pybreaker Circuit Breaker.

Protects the Campaign Analysis Worker from cascading LLM failures:
- Opens after 5 consecutive failures.
- Attempts recovery after a 30-second reset timeout.
- Enforces a 180-second HTTP timeout per request.
"""

from __future__ import annotations

import asyncio
from typing import Any

import httpx
import pybreaker
import structlog

logger = structlog.get_logger(__name__)


class LLMClient:
    """Async-safe HTTP client for calling the simulated LLM API."""

    def __init__(
        self,
        base_url: str,
        endpoint: str = "/api/v1/analyze",
        timeout_seconds: float = 180.0,
        fail_max: int = 5,
        reset_timeout: int = 30,
    ) -> None:
        self.base_url = base_url.rstrip("/")
        self.endpoint = endpoint
        self.timeout_seconds = timeout_seconds

        self._client = httpx.Client(
            base_url=self.base_url,
            timeout=httpx.Timeout(timeout_seconds),
        )
        self._breaker = pybreaker.CircuitBreaker(
            fail_max=fail_max,
            reset_timeout=reset_timeout,
            name="llm_service",
        )

    @property
    def circuit_state(self) -> str:
        """Return the current state of the circuit breaker (closed, open, half-open)."""
        return str(self._breaker.current_state)

    async def analyze_brief(
        self,
        payload: dict[str, Any],
        brief_content: dict[str, Any] | None = None,
    ) -> dict[str, Any]:
        """Send the campaign brief to the LLM API through the circuit breaker."""
        request_body: dict[str, Any] = {
            "jobId": payload.get("jobId"),
            "taskId": payload.get("taskId"),
            "campaignId": payload.get("campaignId"),
            "companyId": payload.get("companyId"),
            "correlationId": payload.get("correlationId"),
            "input": payload.get("input", {}),
        }
        if brief_content is not None:
            request_body["brief"] = brief_content

        log = logger.bind(
            job_id=payload.get("jobId"),
            task_id=payload.get("taskId"),
            endpoint=self.endpoint,
            circuit_state=self.circuit_state,
        )
        log.info("llm_request_started")

        try:
            result = await asyncio.to_thread(
                self._breaker.call,
                self._post_analyze,
                request_body,
            )
            log.info("llm_request_succeeded")
            return result
        except pybreaker.CircuitBreakerError:
            log.warning("llm_circuit_open", fail_counter=self._breaker.fail_counter)
            raise
        except httpx.TimeoutException as exc:
            log.error(
                "llm_request_timeout",
                timeout_seconds=self.timeout_seconds,
                error=str(exc),
            )
            raise
        except httpx.HTTPError as exc:
            log.error("llm_request_failed", error=str(exc))
            raise

    def _post_analyze(self, request_body: dict[str, Any]) -> dict[str, Any]:
        """Execute the synchronous HTTP POST request inside the circuit breaker."""
        response = self._client.post(self.endpoint, json=request_body)
        response.raise_for_status()

        data = response.json()
        if not isinstance(data, dict):
            raise ValueError("LLM service response must be a JSON object")
        return data

    def close(self) -> None:
        """Close the underlying HTTP connection pool."""
        self._client.close()
