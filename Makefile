GO ?= go
GOLANGCI_LINT ?= golangci-lint

.PHONY: check test vet lint fmt deps tidy
check: vet test

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

lint:
	$(GOLANGCI_LINT) run --config .golangci.yml ./...

fmt:
	$(GO) fmt ./...

deps:
	$(GO) mod download

tidy:
	$(GO) mod tidy
