P ?= 4
PARALLEL ?= 4

.PHONY: help build test test-race test-short test-verbose lint vet openapi seed

# Show available make targets.
help:
	@echo "Available targets:"
	@echo "  make test                         Run tests with default concurrency"
	@echo "  make test P=2 PARALLEL=8          Override concurrency"
	@echo "  make test-race                    Run tests with the race detector"
	@echo "  make test-short                   Run unit tests only (no database required)"
	@echo "  make test-verbose                 Run tests with verbose output"
	@echo "  make build                        Build all binaries"
	@echo "  make vet                          Run go vet"
	@echo "  make openapi                      Generate OpenAPI 3.1 specification"
	@echo "  make seed                         Seed the development database"

# Build all binaries.
build:
	go build ./...

# Run all unit and integration tests.
test:
	go run ./cmd/test -p $(P) -parallel $(PARALLEL) ./...

# Run all unit and integration tests with the race detector.
test-race:
	go run ./cmd/test -p $(P) -parallel $(PARALLEL) -race ./...

# Same as test but skip integration tests (no database required).
test-short:
	go test -race -short ./...

# Run all unit and integration tests with verbose output.
test-verbose:
	go run ./cmd/test -p $(P) -parallel $(PARALLEL) -v ./...

# Run go vet.
vet:
	go vet ./...

# Generate OpenAPI 3.1 specification.
openapi:
	go tool swag init \
		--generalInfo cmd/api/doc.go \
		--dir . \
		--output docs/openapi \
		--outputTypes json,yaml \
		--v3.1 \
		--parseInternal

# Seed the development database.
seed:
	psql "$$DB_URL" -f db/seeds/001_venues.sql
