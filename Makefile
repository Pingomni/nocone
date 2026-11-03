.PHONY: dev-up dev-down web build test lint run

dev-up:
	./scripts/dev.sh start

dev-down:
	./scripts/dev.sh stop

web:
	cd web && npm run build

build: web
	go build -o bin/nocone ./cmd/nocone

# Integration tests share the local test database, so packages run one at a time; source .dev/env first.
test:
	go vet ./...
	go test -p 1 -race ./...

lint:
	cd web && npm run lint

run: build
	./bin/nocone migrate && ./bin/nocone server
