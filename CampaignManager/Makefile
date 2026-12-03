.DEFAULT_GOAL := help

PYTHON ?= python
PORT   ?= 8080

.PHONY: help install run test fmt fmt-check lint secrets vuln openapi check clean

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

install: ## Install runtime and development dependencies
	$(PYTHON) -m pip install -r requirements-dev.txt

run: ## Run the service with auto-reload
	$(PYTHON) -m uvicorn app.main:app --reload --port $(PORT)

test: ## Run unit tests
	$(PYTHON) -m pytest

fmt: ## Format the code
	$(PYTHON) -m ruff format .
	$(PYTHON) -m ruff check --fix --select I .

fmt-check: ## Fail if some files are not formatted
	$(PYTHON) -m ruff format --check .

lint: ## Run ruff lint rules (config in pyproject.toml)
	$(PYTHON) -m ruff check .

secrets: ## Scan this folder for committed secrets
	gitleaks dir --config .gitleaks.toml --redact --no-banner .

vuln: ## Check dependencies for known vulnerabilities
	$(PYTHON) -m pip_audit -r requirements.txt

openapi: ## Export the OpenAPI contract to docs/openapi.yaml
	$(PYTHON) scripts/export_openapi.py

check: fmt-check lint test secrets ## Run every check required before a commit

clean: ## Remove caches
	rm -rf .pytest_cache .ruff_cache
	find . -type d -name __pycache__ -prune -exec rm -rf {} +
