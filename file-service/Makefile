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

.PHONY: help build run test cover fmt fmt-check vet lint secrets vuln check clean

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build the binary into bin/
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(BINARY) ./cmd/$(BINARY)

run: build ## Build and run the service
	./$(BIN_DIR)/$(BINARY) run

test: ## Run unit tests with the race detector
	go test -race -count=1 ./...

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
