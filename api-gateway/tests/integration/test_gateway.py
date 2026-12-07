"""Integration tests: the gateway image in front of fake backends (tests/integration/compose.yml).

Skipped unless GATEWAY_IT=1, which `make integration` and the CI integration job set.
"""

import os
import socket
import ssl
import time
from pathlib import Path

import httpx
import pytest

pytestmark = pytest.mark.skipif(
    os.environ.get("GATEWAY_IT") != "1", reason="needs the integration stack: make integration"
)

HOST = "127.0.0.1"
HTTP = f"http://{HOST}:18080"
HTTPS = f"https://{HOST}:18443"
CERT = Path(__file__).resolve().parents[2] / "certs" / "tls.crt"


@pytest.fixture(scope="module")
def client():
    # Trust only our dev certificate: this also proves Traefik serves it, not its default one.
    trusted = ssl.create_default_context(cafile=str(CERT))
    with httpx.Client(verify=trusted, timeout=5) as client:
        _wait_for_the_route(client)
        yield client


def _wait_for_the_route(client: httpx.Client, seconds: float = 20) -> None:
    """compose --wait only waits for the ping: give the Docker provider time to see the backend."""
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            if client.get(f"{HTTPS}/api/v1/test/ready").status_code == 200:
                return
        except httpx.TransportError:
            pass
        time.sleep(0.5)
    pytest.fail(f"the test route did not answer within {seconds} s")


def _handshake(max_version: ssl.TLSVersion) -> str:
    """Open a TLS connection limited to max_version; return the negotiated version."""
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    context.check_hostname = False
    context.verify_mode = ssl.CERT_NONE
    context.minimum_version = ssl.TLSVersion.TLSv1
    context.maximum_version = max_version
    context.set_ciphers("DEFAULT:@SECLEVEL=0")  # let the client offer old versions
    with (
        socket.create_connection((HOST, 18443), timeout=5) as raw,
        context.wrap_socket(raw) as tls,
    ):
        return tls.version()


def test_http_redirects_permanently_to_https_keeping_the_path(client: httpx.Client) -> None:
    response = client.get(f"{HTTP}/api/v1/test/items?page=2", follow_redirects=False)

    assert response.status_code in (301, 308)
    assert response.headers["location"] == f"https://{HOST}/api/v1/test/items?page=2"


def test_a_public_route_answers_over_https(client: httpx.Client) -> None:
    response = client.get(f"{HTTPS}/api/v1/test/hello")

    assert response.status_code == 200
    assert "GET /api/v1/test/hello" in response.text  # whoami echoes the request, no stripPrefix


def test_a_routed_answer_has_the_security_headers(client: httpx.Client) -> None:
    # Entrypoint middlewares run on every router, so a service cannot forget them.
    headers = client.get(f"{HTTPS}/api/v1/test/hello").headers

    assert headers["strict-transport-security"].startswith("max-age=31536000")
    assert headers["x-content-type-options"] == "nosniff"
    assert headers["x-frame-options"] == "DENY"


def test_tls_1_2_is_accepted_and_older_versions_are_refused() -> None:
    assert _handshake(ssl.TLSVersion.TLSv1_2) == "TLSv1.2"
    with pytest.raises(ssl.SSLError):
        _handshake(ssl.TLSVersion.TLSv1_1)


@pytest.mark.parametrize("path", ["/", "/no-such-route", "/api/v1/unknown"])
def test_unknown_routes_answer_404(client: httpx.Client, path: str) -> None:
    assert client.get(f"{HTTPS}{path}").status_code == 404


@pytest.mark.parametrize("path", ["/ping", "/metrics", "/health/live", "/health/ready"])
def test_operations_routes_are_not_reachable_from_outside(client: httpx.Client, path: str) -> None:
    assert client.get(f"{HTTPS}{path}").status_code == 404
