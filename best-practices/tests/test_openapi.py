"""The committed API contract (docs/openapi.json) must describe the code."""

import json

from app.main import app
from scripts.export_openapi import OUTPUT


def test_the_committed_contract_matches_the_code():
    assert json.loads(OUTPUT.read_text(encoding="utf-8")) == app.openapi(), "Run: python -m scripts.export_openapi"


def test_errors_use_our_format_and_never_422():
    for path, operations in app.openapi()["paths"].items():
        if path.startswith("/health/"):
            continue
        for operation in operations.values():
            failures = {s: r for s, r in operation["responses"].items() if s >= "400"}
            assert failures and "422" not in failures
            for response in failures.values():
                assert response["content"]["application/json"]["schema"] == {
                    "$ref": "#/components/schemas/ErrorResponse"
                }
