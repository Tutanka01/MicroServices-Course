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
MIB = 1024 * 1024
READY = {"Authorization": "Bearer it-ready"}  # its own bucket of the per-user limit


@pytest.fixture(scope="module")
def client():
    # Trust only our dev certificate: this also proves Traefik serves it, not its default one.
    trusted = ssl.create_default_context(cafile=str(CERT))
    with httpx.Client(verify=trusted, timeout=5) as client:
        _wait_for_the_route(client)
        yield client


def _wait_for_the_route(client: httpx.Client, seconds: float = 20) -> None:
    """compose --wait only waits for the ping: give the Docker provider time to see the backends."""
    _eventually(
        lambda: all(
            client.get(f"{HTTPS}{path}/ready", headers=READY).status_code == 200
            for path in ("/api/v1/test", "/api/v1/limited", "/api/v1/replicas")
        ),
        seconds,
    )


def _eventually(condition, seconds: float = 10) -> None:
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            if condition():
                return
        except httpx.TransportError:
            pass
        time.sleep(0.5)
    pytest.fail(f"not true after {seconds} s")


def _hostname(whoami_answer: str) -> str:
    return next(line for line in whoami_answer.splitlines() if line.startswith("Hostname:"))


def _replicas_answering(client: httpx.Client, requests: int = 10) -> set[str]:
    return {_hostname(client.get(f"{HTTPS}/api/v1/replicas/x").text) for _ in range(requests)}


def _raw_status(request: bytes) -> int:
    """Send a request head without its body; return the status code of the answer."""
    context = ssl.create_default_context(cafile=str(CERT))
    with (
        socket.create_connection((HOST, 18443), timeout=5) as raw,
        context.wrap_socket(raw, server_hostname=HOST) as tls,
    ):
        tls.sendall(request)
        status_line = tls.recv(256).split(b"\r\n", 1)[0]
    return int(status_line.split()[1])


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


def test_a_service_that_takes_over_30_seconds_gives_504(client: httpx.Client) -> None:
    started = time.monotonic()
    # whoami waits before answering; the client waits longer than the gateway.
    response = client.get(f"{HTTPS}/api/v1/test/slow?wait=31s", timeout=45)

    assert response.status_code == 504
    assert 29 <= time.monotonic() - started < 35


def test_round_robin_sends_requests_to_both_replicas(client: httpx.Client) -> None:
    _eventually(lambda: len(_replicas_answering(client)) == 2)


def test_a_replica_that_fails_its_health_check_gets_no_traffic(client: httpx.Client) -> None:
    with httpx.Client(base_url="http://127.0.0.1:18081", timeout=5) as replica_a:
        failing = _hostname(replica_a.get("/").text)
        replica_a.post("/health", content="500")
        try:
            _eventually(lambda: failing not in _replicas_answering(client))
            assert failing not in _replicas_answering(client, 20)
        finally:
            replica_a.post("/health", content="200")
    _eventually(lambda: len(_replicas_answering(client)) == 2)  # back in rotation


def test_the_per_user_limit_answers_429_with_retry_after(client: httpx.Client) -> None:
    alice = {"Authorization": "Bearer it-alice"}
    answers = [client.get(f"{HTTPS}/api/v1/limited/x", headers=alice) for _ in range(80)]
    codes = [answer.status_code for answer in answers]

    assert codes[:40] == [200] * 40  # the burst
    limited = [answer for answer in answers if answer.status_code == 429]
    assert limited, "80 requests in well under a second must go over 20/s with burst 40"
    assert limited[0].headers["retry-after"].isdigit()

    # The bucket belongs to that Authorization value: another user is not affected.
    bob = {"Authorization": "Bearer it-bob"}
    assert client.get(f"{HTTPS}/api/v1/limited/x", headers=bob).status_code == 200


def test_a_body_over_21_mib_is_refused_at_the_edge() -> None:
    head = (
        "POST /api/v1/limited/upload HTTP/1.1\r\n"
        f"Host: {HOST}\r\n"
        "Authorization: Bearer it-big\r\n"
        f"Content-Length: {21 * MIB + 1}\r\n\r\n"
    )
    # Refused from the declared length, before any of the body is sent.
    assert _raw_status(head.encode()) == 413


def test_a_20_mib_brief_goes_through(client: httpx.Client) -> None:
    upload = {"Authorization": "Bearer it-upload"}
    response = client.post(
        f"{HTTPS}/api/v1/limited/upload", content=b"x" * (20 * MIB), headers=upload, timeout=30
    )

    assert response.status_code == 200
