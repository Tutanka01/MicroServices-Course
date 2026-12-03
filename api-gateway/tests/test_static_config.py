from pathlib import Path

import yaml

TRAEFIK = Path(__file__).resolve().parents[1] / "traefik"
CONFIG = yaml.safe_load((TRAEFIK / "traefik.yml").read_text(encoding="utf-8"))


def test_entrypoints_are_http_https_and_an_internal_one():
    addresses = {name: ep["address"] for name, ep in CONFIG["entryPoints"].items()}

    assert addresses == {"web": ":80", "websecure": ":443", "metrics": ":8082"}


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
