SHELL := /bin/bash
-include .env
export

SQLC_VERSION := v1.31.1
TEST_DATABASE_URL ?= postgres://cronphi:cronphi@localhost:5432/cronphi_test?sslmode=disable

.PHONY: run build test test-unit generate check-generated lint vuln fmt db-up migrate bootstrap

run:            ## run the API (loads .env)
	go run ./cmd/server serve

build:
	CGO_ENABLED=0 go build -trimpath -o bin/server ./cmd/server
	CGO_ENABLED=0 go build -trimpath -o bin/wsclient ./cmd/wsclient

test:           ## all tests, including end-to-end against TEST_DATABASE_URL (schema is dropped!)
	TEST_DATABASE_URL="$(TEST_DATABASE_URL)" go test -race -count=1 ./...

test-unit:
	go test -race -count=1 ./...

generate:       ## regenerate typed queries from db/queries
	go run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION) generate

check-generated:
	go run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION) diff

fmt:
	gofmt -w cmd internal db

lint:
	test -z "$$(gofmt -l cmd internal db)" || (gofmt -l cmd internal db; exit 1)
	go vet ./...
	go run honnef.co/go/tools/cmd/staticcheck@latest ./...

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

db-up:          ## start the dev database and create the test database
	docker compose up -d --wait postgres
	docker compose exec -T postgres psql -U cronphi -tc "SELECT 1 FROM pg_database WHERE datname='cronphi_test'" | grep -q 1 || \
		docker compose exec -T postgres createdb -U cronphi cronphi_test

migrate:
	go run ./cmd/server migrate up

bootstrap:      ## make bootstrap OUTLET="My Café" NAME="Owner" EMAIL=owner@example.com (asks for the password)
	@read -rsp "Admin password (min 10 chars): " pw; echo; \
	BOOTSTRAP_ADMIN_PASSWORD="$$pw" go run ./cmd/server bootstrap -outlet "$(OUTLET)" -admin-name "$(NAME)" -admin-email "$(EMAIL)"
