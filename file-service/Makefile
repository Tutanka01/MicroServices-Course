.DEFAULT_GOAL := help

BINARY      := file-service
BIN_DIR     := bin
MODULE      := github.com/Tutanka01/MicroServices-Course/file-service
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT      ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
LDFLAGS     := -s -w \
               -X $(MODULE)/internal/buildinfo.Version=$(VERSION) \
               -X $(MODULE)/internal/buildinfo.Commit=$(COMMIT)
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@latest
DEV_ENV     := deploy/minio/dev.env
DEV_COMPOSE := docker compose --env-file $(DEV_ENV) -f docker-compose.dev.yml
DEV_KEYS    := data/dev
IMAGE       ?= file-service:dev

.PHONY: help build run run-dev dev-keys docker-build test test-integration cover dev-env dev-up dev-service dev-down dev-clean fmt fmt-check vet lint secrets vuln check clean

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build the binary into bin/
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(BINARY) ./cmd/$(BINARY)

run: build ## Build and run the service
	./$(BIN_DIR)/$(BINARY) run

# Like test-integration, the secrets stay inside the recipe. Variables already
# set in the environment (FS_HTTP_ADDR, FS_LOG_LEVEL...) are kept.
run-dev: build dev-env dev-keys ## Run the service on the host against the dev stack (make dev-up first)
	@set -a && . ./$(DEV_ENV) && set +a && \
	FS_MINIO_ENDPOINT="$${FS_MINIO_ENDPOINT:-127.0.0.1:$${FS_DEV_MINIO_PORT:-9000}}" \
	FS_DB_PATH="$${FS_DB_PATH:-data/file.db}" \
	FS_JWT_PUBLIC_KEY_PATH="$${FS_JWT_PUBLIC_KEY_PATH:-$(DEV_KEYS)/jwt_public.pem}" \
	./$(BIN_DIR)/$(BINARY) run

dev-keys: ## Generate the local key pair that stands in for the auth service (git-ignored)
	@sh deploy/dev/gen-dev-keys.sh $(DEV_KEYS)

test: ## Run unit tests with the race detector
	go test -race -count=1 ./...

# The secrets are read from $(DEV_ENV) inside the recipe, never echoed by make.
test-integration: ## Run integration tests against the dev stack (make dev-up first)
	@test -f $(DEV_ENV) || { echo "$(DEV_ENV) is missing: run make dev-up first"; exit 1; }
	@set -a && . ./$(DEV_ENV) && set +a && \
	FS_TEST_MINIO_ENDPOINT="$${FS_TEST_MINIO_ENDPOINT:-127.0.0.1:$${FS_DEV_MINIO_PORT:-9000}}" \
	FS_TEST_MINIO_ACCESS_KEY="$$FS_MINIO_ACCESS_KEY" FS_TEST_MINIO_SECRET_KEY="$$FS_MINIO_SECRET_KEY" \
	go test -race -count=1 -p 1 -tags integration ./...

# Not a file target: the script keeps an existing file and only appends the
# variables added since it was generated.
dev-env: ## Generate the local dev secrets (git-ignored), or complete an older file
	@sh deploy/minio/gen-dev-env.sh $(DEV_ENV)

$(DEV_ENV):
	@sh deploy/minio/gen-dev-env.sh $@

# `up --wait` counts the one-shot minio-init as failed once it exits, even with
# code 0: wait for MinIO, then run the init in the foreground (exit code checked).
dev-up: dev-env ## Start the dev stack (MinIO + bucket, encryption, service user)
	$(DEV_COMPOSE) up -d --wait minio
	$(DEV_COMPOSE) run --rm minio-init

docker-build: ## Build the container image (IMAGE=file-service:dev)
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) -t $(IMAGE) .

# The services are named, so the one-shot minio-init is not waited for (see dev-up).
dev-service: dev-up dev-keys ## Start two replicas of the service behind a gateway (http://127.0.0.1:8088)
	FS_VERSION=$(VERSION) FS_COMMIT=$(COMMIT) $(DEV_COMPOSE) --profile service up -d --build --wait \
		--scale file-service=2 file-service gateway

dev-down: dev-env ## Stop the dev stack (service included) and remove its containers (keeps data)
	$(DEV_COMPOSE) --profile service down

dev-clean: dev-env ## Stop the dev stack and delete its volumes (MinIO data, file database)
	$(DEV_COMPOSE) --profile service down --volumes

cover: ## Run unit tests and print the coverage per function
	go test -count=1 -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -n 1

fmt: ## Format the code
	gofmt -w .

fmt-check: ## Fail if some files are not gofmt-formatted
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "Files not formatted:"; echo "$$out"; exit 1; fi

vet: ## Run go vet
	go vet ./...

lint: ## Run golangci-lint (integration tests included)
	golangci-lint run --build-tags integration ./...

secrets: ## Scan the service folder for committed secrets
	gitleaks dir --config .gitleaks.toml --redact --no-banner .

vuln: ## Check dependencies for known vulnerabilities
	go run $(GOVULNCHECK) ./...

check: fmt-check vet lint test secrets ## Run every check required before a commit

clean: ## Remove build artifacts
	rm -rf $(BIN_DIR) coverage.out
