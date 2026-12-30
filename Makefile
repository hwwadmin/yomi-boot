GO ?= go
GOLANGCI_LINT ?= golangci-lint

.PHONY: check test vet lint fmt deps tidy check-release
check: vet test

check-release: export GOWORK := off
check-release:
	$(GO) mod tidy -diff
	$(GO) vet ./...
	$(GO) test -count=1 ./...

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
