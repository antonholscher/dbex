.PHONY: build install run playground pg-playground test lint

build:
	go build -o bin/dbex ./cmd/dbex

install:
	go install ./cmd/dbex

run: build
	./bin/dbex playground/shop.db

# (Re)create the SQLite playground database.
playground:
	go run ./scripts/seed -sqlite playground/shop.db

# Seed a Postgres database, e.g. make pg-playground PG=postgres://localhost/dbex_playground
pg-playground:
	go run ./scripts/seed -dsn "$(PG)"

test:
	go test ./...

lint:
	go vet ./...
