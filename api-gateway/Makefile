.DEFAULT_GOAL := help

PYTHON ?= python
YAML   := . ../.github/workflows/api-gateway.yml

.PHONY: help install test fmt fmt-check lint secrets check clean

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

install: ## Install development dependencies
	$(PYTHON) -m pip install -r requirements-dev.txt

test: ## Run tests
	$(PYTHON) -m pytest

fmt: ## Format the Python code
	$(PYTHON) -m ruff format .
	$(PYTHON) -m ruff check --fix --select I .

fmt-check: ## Fail if some files are not formatted
	$(PYTHON) -m ruff format --check .

lint: ## Lint Python (ruff) and YAML (yamllint)
	$(PYTHON) -m ruff check .
	$(PYTHON) -m yamllint --strict $(YAML)

secrets: ## Scan this folder for committed secrets
	gitleaks dir --config .gitleaks.toml --redact --no-banner .

check: fmt-check lint test secrets ## Run every check required before a commit

clean: ## Remove caches
	rm -rf .pytest_cache .ruff_cache
	find . -type d -name __pycache__ -prune -exec rm -rf {} +
