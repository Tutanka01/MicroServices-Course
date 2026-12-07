"""The files of traefik/dynamic/: TLS options and the middlewares the entrypoints use."""

from pathlib import Path

import yaml

DYNAMIC = Path(__file__).resolve().parents[1] / "traefik" / "dynamic"
TLS = yaml.safe_load((DYNAMIC / "tls.yml").read_text(encoding="utf-8"))["tls"]
MIDDLEWARES = yaml.safe_load((DYNAMIC / "middlewares.yml").read_text(encoding="utf-8"))
MIDDLEWARES = MIDDLEWARES["http"]["middlewares"]


def test_tls_1_2_is_the_minimum():
    assert TLS["options"]["default"]["minVersion"] == "VersionTLS12"


def test_only_forward_secret_aead_cipher_suites_are_offered():
    suites = TLS["options"]["default"]["cipherSuites"]

    assert suites
    assert all(s.startswith("TLS_ECDHE_") for s in suites)
    assert all(
        s.endswith(("_GCM_SHA256", "_GCM_SHA384", "_CHACHA20_POLY1305_SHA256")) for s in suites
    )


def test_the_default_certificate_is_read_from_the_mounted_folder():
    certificate = TLS["stores"]["default"]["defaultCertificate"]

    assert certificate == {"certFile": "/certs/tls.crt", "keyFile": "/certs/tls.key"}


def test_the_entrypoint_middleware_exists():
    static = yaml.safe_load((DYNAMIC.parent / "traefik.yml").read_text(encoding="utf-8"))
    used = static["entryPoints"]["websecure"]["http"]["middlewares"]

    assert [name.removesuffix("@file") for name in used] == list(MIDDLEWARES)


def test_security_headers():
    headers = MIDDLEWARES["security-headers"]["headers"]

    assert headers["stsSeconds"] == 31536000
    assert headers["stsIncludeSubdomains"] is True
    assert headers["contentTypeNosniff"] is True
    assert headers["frameDeny"] is True
    assert headers["referrerPolicy"] == "strict-origin-when-cross-origin"
