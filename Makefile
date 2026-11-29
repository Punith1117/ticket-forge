.PHONY: build test test-race test-short test-verbose lint vet openapi

# Build all binaries.
build:
	go build ./...

# Run all tests with the race detector.
# -p 1 serialises package execution to prevent integration tests from
# polluting each other's shared PostgreSQL test database.
test:
	go test -race -p 1 ./...

# Same as test but skip integration tests (no database required).
test-short:
	go test -race -short ./...

# Run the race detector with verbose output.
test-verbose:
	go test -race -p 1 -v ./...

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
