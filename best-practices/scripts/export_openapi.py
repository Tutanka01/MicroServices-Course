"""Write the OpenAPI contract of the service to docs/openapi.json.

Run it from the service folder after changing a route or a model:

    python -m scripts.export_openapi

tests/test_openapi.py fails while the file differs from the code.
"""

import json
from pathlib import Path

from app.main import app

OUTPUT = Path(__file__).resolve().parent.parent / "docs" / "openapi.json"

if __name__ == "__main__":
    text = json.dumps(app.openapi(), indent=2, ensure_ascii=False) + "\n"
    OUTPUT.write_text(text, encoding="utf-8", newline="\n")
    print(f"Wrote {OUTPUT}")
