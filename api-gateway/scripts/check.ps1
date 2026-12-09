# Windows equivalent of `make check`: run every check required before a commit.
# Usage (from the api-gateway folder, with the virtual environment active):
#   .\scripts\check.ps1

$ErrorActionPreference = "Stop"
Set-Location (Split-Path -Parent $PSScriptRoot)

function Invoke-Step([string]$Name, [scriptblock]$Command) {
    Write-Host "==> $Name" -ForegroundColor Cyan
    & $Command
    if ($LASTEXITCODE -ne 0) {
        Write-Host "FAILED: $Name" -ForegroundColor Red
        exit $LASTEXITCODE
    }
}

Invoke-Step "Format check" { python -m ruff format --check . }
Invoke-Step "Lint" { python -m ruff check . }
Invoke-Step "YAML lint" { python -m yamllint --strict . ../.github/workflows/api-gateway.yml }
Invoke-Step "Tests" { python -m pytest }

if (Get-Command go -ErrorAction SilentlyContinue) {
    Push-Location plugins/correlationid
    Invoke-Step "Go format" { $unformatted = gofmt -l .; if ($unformatted) { $unformatted; cmd /c exit 1 } }
    Invoke-Step "Go vet" { go vet ./... }
    Invoke-Step "Go tests" { go test ./... }
    Pop-Location
} else {
    Write-Host "==> Go checks skipped: Go is not installed (CI still runs them)" -ForegroundColor Yellow
}

if (Get-Command gitleaks -ErrorAction SilentlyContinue) {
    Invoke-Step "Secret scan" { gitleaks dir --config .gitleaks.toml --redact --no-banner . }
} else {
    Write-Host "==> Secret scan skipped: gitleaks is not installed (CI still runs it)" -ForegroundColor Yellow
}

Write-Host "All checks passed." -ForegroundColor Green
