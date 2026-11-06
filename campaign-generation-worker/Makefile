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

.PHONY: help build run test fmt fmt-check vet lint secrets vuln check clean

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build the binary into bin/
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(BINARY) ./cmd/$(BINARY)

run: build ## Build and run the worker
	./$(BIN_DIR)/$(BINARY) run

test: ## Run unit tests with the race detector
	go test -race -count=1 ./...

fmt: ## Format the code
	gofmt -w .

fmt-check: ## Fail if some files are not gofmt-formatted
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "Files not formatted:"; echo "$$out"; exit 1; fi

vet: ## Run go vet
	go vet ./...

lint: ## Run golangci-lint
	golangci-lint run ./...

secrets: ## Scan the worker folder for committed secrets
	gitleaks dir --config .gitleaks.toml --redact --no-banner .

vuln: ## Check dependencies for known vulnerabilities
	go run $(GOVULNCHECK) ./...

check: fmt-check vet lint test secrets ## Run every check required before a commit

clean: ## Remove build artifacts
	rm -rf $(BIN_DIR)
