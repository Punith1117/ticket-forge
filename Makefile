.PHONY: build test test-race test-short test-verbose lint vet openapi test-db-create seed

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

# Create the test database if it doesn't exist.
test-db-create:
	@podman exec ticketforge-postgres sh -c '\
		if ! psql -U "$$POSTGRES_USER" -d postgres -tAc \
			"SELECT 1 FROM pg_database WHERE datname = '\''ticketforge_test'\''" | grep -q 1; then \
			createdb -U "$$POSTGRES_USER" ticketforge_test; \
		fi'

# Seed both development and test databases.
seed:
	psql "$$DB_URL" -f db/seeds/001_venues.sql
	psql "$$TEST_DB_URL" -f db/seeds/001_venues.sql
