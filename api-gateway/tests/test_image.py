"""The Dockerfile and .dockerignore of the gateway image."""

from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
DOCKERFILE = (ROOT / "Dockerfile").read_text(encoding="utf-8")
IGNORED = (ROOT / ".dockerignore").read_text(encoding="utf-8").splitlines()


def _instructions(keyword: str) -> list[str]:
    return [line for line in DOCKERFILE.splitlines() if line.startswith(f"{keyword} ")]


def test_the_traefik_version_is_pinned_to_one_that_talks_to_docker_29():
    assert _instructions("FROM") == ["FROM traefik:v3.6"]


def test_only_the_configuration_is_copied():
    assert _instructions("COPY") == [
        "COPY traefik/traefik.yml /etc/traefik/traefik.yml",
        "COPY traefik/dynamic/ /etc/traefik/dynamic/",
    ]


def test_the_build_context_holds_no_certificates_or_secrets():
    # Everything is ignored except traefik/: certs/, .env and tests never reach the image.
    assert IGNORED[1:] == ["*", "!traefik/", "traefik/**/README.md"]


def test_the_healthcheck_uses_the_ping():
    assert 'CMD ["traefik", "healthcheck", "--ping"]' in DOCKERFILE
    assert _instructions("HEALTHCHECK")
