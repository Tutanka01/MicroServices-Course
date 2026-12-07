from pathlib import Path

GITIGNORE = Path(__file__).resolve().parents[1] / ".gitignore"


def test_local_only_files_are_ignored():
    rules = GITIGNORE.read_text(encoding="utf-8").splitlines()

    assert {"implementation.md", "certs/", ".env"} <= set(rules)
