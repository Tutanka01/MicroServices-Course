# Campaign Manager

Service of the Brightfield platform that manages campaigns, briefs and generation jobs.
It is the single source of truth for the state of every job.

## Run locally (Windows PowerShell)

```powershell
cd CampaignManager
python -m venv .venv
.\.venv\Scripts\Activate.ps1
pip install -r requirements-dev.txt
Copy-Item .env.example .env
uvicorn app.main:app --reload --port 8080
```

Open http://localhost:8080/docs to see the API.

## Run the tests

```powershell
pytest
```

## Configuration

All settings are read from environment variables (see `.env.example`).
Never commit the `.env` file or any key.
