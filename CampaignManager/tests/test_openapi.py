import importlib.util
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location("export_openapi", ROOT / "scripts/export_openapi.py")
export_openapi = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(export_openapi)

CONTRACT = yaml.safe_load(export_openapi.render())
PUBLIC_OPERATIONS = [
    operation
    for path, operations in CONTRACT["paths"].items()
    if path.startswith("/api/v1/")
    for operation in operations.values()
]


def test_the_committed_contract_matches_the_code() -> None:
    committed = yaml.safe_load(export_openapi.OUTPUT.read_text(encoding="utf-8"))

    assert committed == CONTRACT, "Run: python scripts/export_openapi.py"


def test_every_public_route_has_a_summary_and_needs_a_token() -> None:
    assert len(PUBLIC_OPERATIONS) == 10
    for operation in PUBLIC_OPERATIONS:
        assert operation["summary"]
        assert operation["security"] == [{"bearerAuth": []}]
        assert {"401", "403"} <= operation["responses"].keys()


def test_errors_use_the_unified_model_and_never_422() -> None:
    for operation in PUBLIC_OPERATIONS:
        assert "422" not in operation["responses"]
        for status, response in operation["responses"].items():
            if status.startswith(("4", "5")):
                content = response["content"]["application/json"]
                assert content["schema"] == {"$ref": "#/components/schemas/ErrorResponse"}


def test_rate_limits_and_outages_tell_when_to_retry() -> None:
    for operation in PUBLIC_OPERATIONS:
        for status in ("429", "503"):
            if status in operation["responses"]:
                assert "Retry-After" in operation["responses"][status]["headers"]


def test_health_and_metrics_need_no_token() -> None:
    assert "security" not in CONTRACT["paths"]["/health/ready"]["get"]
    assert "/metrics" not in CONTRACT["paths"]
