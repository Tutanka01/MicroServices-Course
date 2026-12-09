"""Metrics, access log and the correlation-id plugin (SAD Table 14)."""

import re
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[1]
STATIC = yaml.safe_load((ROOT / "traefik" / "traefik.yml").read_text(encoding="utf-8"))
DYNAMIC = yaml.safe_load(
    (ROOT / "traefik" / "dynamic" / "middlewares.yml").read_text(encoding="utf-8")
)
PLUGIN = ROOT / "plugins" / "correlationid"
MANIFEST = yaml.safe_load((PLUGIN / ".traefik.yml").read_text(encoding="utf-8"))


def test_metrics_are_served_on_the_internal_entrypoint_only():
    prometheus = STATIC["metrics"]["prometheus"]

    assert prometheus["entryPoint"] == "metrics"
    assert prometheus["addEntryPointsLabels"] is True
    assert prometheus["addRoutersLabels"] is True
    assert prometheus["addServicesLabels"] is True


def test_the_access_log_is_json_and_drops_request_headers():
    access_log = STATIC["accessLog"]

    assert access_log["format"] == "json"
    assert "filePath" not in access_log  # stdout, collected with the container logs
    assert access_log["fields"]["headers"]["defaultMode"] == "drop"


def test_the_access_log_keeps_only_harmless_headers():
    kept = STATIC["accessLog"]["fields"]["headers"]["names"]

    assert kept == {"X-Correlation-Id": "keep", "User-Agent": "keep"}
    # Matched against Go's canonical form of the header name, so the case matters.
    assert all(name.title() == name for name in kept)


def test_the_plugin_is_declared_with_the_module_its_manifest_imports():
    module = STATIC["experimental"]["localPlugins"]["correlation-id"]["moduleName"]

    assert module == MANIFEST["import"] == "brightfield/correlationid"
    assert MANIFEST["type"] == "middleware"
    assert MANIFEST["displayName"]
    assert MANIFEST["summary"]
    assert MANIFEST["testData"]


def test_the_go_module_matches_the_plugin_name():
    go_mod = (PLUGIN / "go.mod").read_text(encoding="utf-8")

    assert re.search(r"^module brightfield/correlationid$", go_mod, re.MULTILINE)


def test_the_middleware_uses_the_plugin_with_the_header_of_the_services():
    middleware = DYNAMIC["http"]["middlewares"]["correlation-id"]

    assert middleware == {"plugin": {"correlation-id": {"headerName": "X-Correlation-ID"}}}


def test_the_plugin_only_uses_the_standard_library():
    # Yaegi cannot load third-party packages that are not vendored.
    source = (PLUGIN / "correlationid.go").read_text(encoding="utf-8")
    imports = re.search(r"import \((.*?)\)", source, re.DOTALL).group(1)

    assert all("." not in line for line in imports.split())
