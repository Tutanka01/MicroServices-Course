from pathlib import Path

import yaml

TRAEFIK = Path(__file__).resolve().parents[1] / "traefik"
CONFIG = yaml.safe_load((TRAEFIK / "traefik.yml").read_text(encoding="utf-8"))


def test_entrypoints_are_http_https_and_an_internal_one():
    addresses = {name: ep["address"] for name, ep in CONFIG["entryPoints"].items()}

    assert addresses == {"web": ":80", "websecure": ":443", "metrics": ":8082"}


def test_http_only_redirects_permanently_to_https():
    redirect = CONFIG["entryPoints"]["web"]["http"]["redirections"]["entryPoint"]

    assert redirect == {"to": "websecure", "scheme": "https", "permanent": True}


def test_https_is_the_default_entrypoint_with_tls_and_security_headers():
    websecure = CONFIG["entryPoints"]["websecure"]

    # asDefault: routers that name no entrypoint (the services' labels) are served on 443 only.
    assert websecure["asDefault"] is True
    assert websecure["http"]["tls"] == {}
    assert websecure["http"]["middlewares"] == ["security-headers@file"]


def test_the_internal_entrypoint_is_never_a_default():
    assert "asDefault" not in CONFIG["entryPoints"]["metrics"]
    assert "asDefault" not in CONFIG["entryPoints"]["web"]


def test_only_labelled_containers_on_the_backend_network_are_routed():
    docker = CONFIG["providers"]["docker"]

    assert docker["exposedByDefault"] is False
    assert docker["network"] == "backend"
    assert docker["endpoint"] == "unix:///var/run/docker.sock"


def test_the_dynamic_folder_is_watched_and_exists():
    file_provider = CONFIG["providers"]["file"]

    assert file_provider == {"directory": "/etc/traefik/dynamic", "watch": True}
    assert (TRAEFIK / "dynamic").is_dir()


def test_ping_is_served_on_the_internal_entrypoint():
    assert CONFIG["ping"] == {"entryPoint": "metrics"}


def test_dashboard_and_api_are_off():
    assert "api" not in CONFIG


def test_logs_are_json():
    assert CONFIG["log"]["format"] == "json"


def test_traefik_does_not_call_home():
    assert CONFIG["global"] == {"checkNewVersion": False, "sendAnonymousUsage": False}
