.PHONY: build test test-race test-short test-verbose lint vet openapi seed

# Build all binaries.
build:
	go build ./...

# Run all unit and integration tests.
test:
	go run ./cmd/test ./...

# Run all unit and integration tests with the race detector.
test-race:
	go run ./cmd/test -race ./...

# Same as test but skip integration tests (no database required).
test-short:
	go test -race -short ./...

# Run all unit and integration tests with verbose output.
test-verbose:
	go run ./cmd/test -v ./...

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
