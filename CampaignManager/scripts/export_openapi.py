"""Write the OpenAPI contract of the Campaign Manager to docs/openapi.yaml.

Run it from CampaignManager/ after changing a route or a model:

    python scripts/export_openapi.py

tests/test_openapi.py fails while the committed file differs from the code.
"""

import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
OUTPUT = ROOT / "docs" / "openapi.yaml"


def render() -> str:
    """The contract as YAML, in the order FastAPI builds it."""
    sys.path.insert(0, str(ROOT))
    from app.config import Settings
    from app.main import create_app

    # Fixed settings: the contract must not depend on the local .env.
    schema = create_app(Settings(_env_file=None, rabbitmq_url="")).openapi()
    return yaml.safe_dump(schema, sort_keys=False, allow_unicode=True, width=100)


def main() -> None:
    OUTPUT.parent.mkdir(parents=True, exist_ok=True)
    OUTPUT.write_text(render(), encoding="utf-8", newline="\n")
    print(f"Wrote {OUTPUT.relative_to(ROOT)}")


if __name__ == "__main__":
    main()
