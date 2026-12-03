.DEFAULT_GOAL := help

BINARY      := generation-worker
BIN_DIR     := bin
MODULE      := github.com/Tutanka01/MicroServices-Course/campaign-generation-worker
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT      ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
LDFLAGS     := -s -w \
               -X $(MODULE)/internal/buildinfo.Version=$(VERSION) \
               -X $(MODULE)/internal/buildinfo.Commit=$(COMMIT)
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@latest
IMAGE       ?= generation-worker:dev
DEV_COMPOSE := docker compose -f docker-compose.dev.yml

.PHONY: help build run test test-integration docker-build dev-up dev-workers dev-down stubs fmt fmt-check vet lint secrets vuln check clean

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build the binary into bin/
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(BINARY) ./cmd/$(BINARY)

run: build ## Build and run the worker
	./$(BIN_DIR)/$(BINARY) run

test: ## Run unit tests with the race detector
	go test -race -count=1 ./...

test-integration: ## Run integration tests against the dev broker (needs GW_TEST_AMQP_URL, see make dev-up)
	@test -n "$$GW_TEST_AMQP_URL" || { echo "GW_TEST_AMQP_URL is not set"; exit 1; }
	go test -race -count=1 -p 1 -tags integration ./...

docker-build: ## Build the container image (IMAGE=generation-worker:dev)
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) -t $(IMAGE) .

dev-up: ## Start the dev stack (RabbitMQ with the shared definitions)
	$(DEV_COMPOSE) up -d --wait

dev-workers: ## Start RabbitMQ + dev stubs + 3 worker containers (needs GW_AMQP_PASSWORD, see README)
	GW_VERSION=$(VERSION) GW_COMMIT=$(COMMIT) $(DEV_COMPOSE) --profile worker up -d --build --wait --scale generation-worker=3

dev-down: ## Stop the dev stack (workers included) and remove its containers
	$(DEV_COMPOSE) --profile worker down

stubs: ## Run the dev stubs of best-practices, auth-company and file-service on 127.0.0.1:8090
	go run ./cmd/devstubs -addr 127.0.0.1:8090

fmt: ## Format the code
	gofmt -w .

fmt-check: ## Fail if some files are not gofmt-formatted
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "Files not formatted:"; echo "$$out"; exit 1; fi

vet: ## Run go vet
	go vet ./...

lint: ## Run golangci-lint (integration tests included)
	golangci-lint run --build-tags integration ./...

secrets: ## Scan the worker folder for committed secrets
	gitleaks dir --config .gitleaks.toml --redact --no-banner .

vuln: ## Check dependencies for known vulnerabilities
	go run $(GOVULNCHECK) ./...

check: fmt-check vet lint test secrets ## Run every check required before a commit

clean: ## Remove build artifacts
	rm -rf $(BIN_DIR)
