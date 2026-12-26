# Makefile for squadai

BINARY     := squadai
CMD_PATH   := ./cmd/squadai
VERSION    ?= dev
LDFLAGS    := -s -w -X main.version=$(VERSION)
CHECK_FAST_PKGS := ./internal/adapters/... ./internal/components/agents/ \
                   ./internal/components/agent_teams/ ./internal/assets/ ./internal/tui/ \
                   ./internal/tokenprofile/tokenizer/
ALL_BUT_CLI = $$(go list ./... | grep -v /internal/cli$$)

.PHONY: all build test test-race test-race-packages check-fast vet fmt fmt-check lint smoke install clean help

# Default target
all: build

## build: Compile the binary to ./squadai
build:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) $(CMD_PATH)

## test: Run all unit tests
test:
	go test $(ALL_BUT_CLI)
	./scripts/test-cli.sh

## check-fast: Focused tests for CLI and agent detection, generated roles, drift (verify --ci), TUI and token ceilings
check-fast:
	go test -count=1 $(CHECK_FAST_PKGS)
	./scripts/test-cli.sh

## test-race: Run all unit tests with race detector
test-race: test-race-packages
	./scripts/test-cli.sh -race

## test-race-packages: The same without the command line tests, which CI spreads over several machines
test-race-packages:
	go test -race $(ALL_BUT_CLI)

## vet: Run go vet static analysis
vet:
	go vet ./...

## fmt: Format all Go source files in-place
fmt:
	gofmt -w .

## fmt-check: Fail if any Go source files need formatting
fmt-check:
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "The following files need formatting (run 'make fmt'):"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

## lint: Run golangci-lint if available, otherwise fall back to go vet
lint:
	@if command -v golangci-lint > /dev/null 2>&1; then \
		golangci-lint run; \
	else \
		echo "golangci-lint not found, falling back to go vet"; \
		go vet ./...; \
	fi

## smoke: Build the binary then run the smoke-test script
smoke: build
	./scripts/smoke-test.sh

## install: Install the binary to GOPATH/bin
install:
	go install -ldflags "$(LDFLAGS)" $(CMD_PATH)

## clean: Remove the built binary, dist/ directory, and test caches
clean:
	rm -f $(BINARY)
	rm -rf dist/
	go clean -testcache

## help: List available targets with descriptions
help:
	@echo "Usage: make <target>"
	@echo ""
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## /  /'
