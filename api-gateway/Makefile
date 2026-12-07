.DEFAULT_GOAL := help

PYTHON ?= python
YAML   := . ../.github/workflows/api-gateway.yml
STACK  := tests/integration/compose.yml
PLUGIN := plugins/correlationid

.PHONY: help install test fmt fmt-check lint secrets plugin cert integration check clean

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

plugin: ## Format check, vet and test the correlation-id plugin (needs Go)
	@test -z "$$(gofmt -l $(PLUGIN))" || { gofmt -d $(PLUGIN); exit 1; }
	cd $(PLUGIN) && go vet ./... && go test ./...

cert: ## Write a self-signed dev certificate into certs/ (git-ignored)
	sh scripts/gen-dev-cert.sh

integration: cert ## Integration tests: build the image, start it with fake backends (needs Docker)
	docker compose -f $(STACK) up -d --build --wait
	GATEWAY_IT=1 $(PYTHON) -m pytest tests/integration; status=$$?; \
		docker compose -f $(STACK) down; exit $$status

check: fmt-check lint test secrets ## Run every check required before a commit

clean: ## Remove caches
	rm -rf .pytest_cache .ruff_cache
	find . -type d -name __pycache__ -prune -exec rm -rf {} +
