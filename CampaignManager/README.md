# Campaign Manager

Part of the **Brightfield** platform (see the Software Architecture Document).

The Campaign Manager is the single source of truth for campaigns, briefs and generation jobs. It:

1. **Manages campaigns (FR2, FR5)**: creates and lists campaigns and their target channels.
2. **Receives briefs (FR4)**: validates the file, streams it to the File Service and publishes the analysis task on `campaign.analysis`.
3. **Runs generation jobs (FR10)**: checks the preconditions (BR3), pins the brand profile and guideline versions (BR5), applies the fair-use limits (BR6), publishes one task per asset on `campaign.generation` and `campaign.media`, and consumes `campaign.results`.
4. **Closes jobs (BR7)**: requests packaging on `campaign.package`, sets the final status and returns a short-lived download link (BR8).

> Status: early scaffolding. Only the application skeleton exists.

## Requirements

- Python 3.11+ (CI and Docker use 3.12)
- [gitleaks](https://github.com/gitleaks/gitleaks) v8 (optional locally, always run in CI)
- `make` (Linux/macOS/CI). On Windows, use `scripts\check.ps1` instead.

## Usage

Windows PowerShell:

```powershell
cd CampaignManager
python -m venv .venv
.\.venv\Scripts\Activate.ps1
pip install -r requirements-dev.txt
Copy-Item .env.example .env
uvicorn app.main:app --reload --port 8080
```

Linux/macOS:

```sh
cd CampaignManager
python -m venv .venv && . .venv/bin/activate
make install
cp .env.example .env
make run
```

Open http://localhost:8080/docs to see the API.

## Development

| Command | Windows equivalent | What it does |
|---|---|---|
| `make check` | `.\scripts\check.ps1` | All checks required before a commit: `fmt-check`, `lint`, `test`, `secrets` |
| `make test` | `python -m pytest` | Unit tests |
| `make lint` | `python -m ruff check .` | Ruff lint rules (config in `pyproject.toml`) |
| `make fmt` | `python -m ruff format .` | Format the code |
| `make secrets` | `gitleaks dir --config .gitleaks.toml --redact --no-banner .` | Secret scan of this folder |
| `make vuln` | `python -m pip_audit -r requirements.txt` | Check dependencies for known vulnerabilities |

CI runs the same checks on every push that touches this folder (`.github/workflows/campaign-manager.yml`).

## Project layout

```
app/
  main.py      application factory and lifespan
  config.py    settings loaded from environment variables
tests/         unit tests
scripts/       developer scripts (check.ps1)
```

## Conventions

- Code, comments, docs and commit messages are in English. Commits use Conventional Commits with the scope `campaign-manager`.
- Never commit secrets. `.env` files are git-ignored, and `.env.example` documents the variables.
