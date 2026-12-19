BINARY  := kluster-mcp
PKG     := github.com/gseshagirirao/kluster-mcp
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X $(PKG)/internal/version.Version=$(VERSION)

.DEFAULT_GOAL := build

.PHONY: help
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-10s %s\n", $$1, $$2}'

.PHONY: build
build: ## Build bin/kluster-mcp
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/$(BINARY)

.PHONY: install
install: ## Install into $GOBIN
	go install -trimpath -ldflags "$(LDFLAGS)" ./cmd/$(BINARY)

.PHONY: run
run: build ## Build and run in read-only mode
	./bin/$(BINARY) --readonly --log-level debug

.PHONY: run-http
run-http: build ## Build and serve Streamable HTTP on 127.0.0.1:8080/mcp (read-only)
	./bin/$(BINARY) --transport http --readonly --log-level debug

.PHONY: test
test: ## Run tests
	go test ./...

.PHONY: policy-check
policy-check: build ## Validate examples/policy.yaml
	./bin/$(BINARY) --validate-policy --policy examples/policy.yaml

.PHONY: fmt
fmt: ## Format code
	gofmt -s -w .

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: lint
lint: ## Run golangci-lint
	golangci-lint run ./...

.PHONY: tidy
tidy: ## Tidy go.mod
	go mod tidy

.PHONY: clean
clean: ## Remove build output
	rm -rf bin
