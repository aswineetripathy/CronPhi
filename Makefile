SHELL := /bin/bash
-include .env
export

SQLC_VERSION := v1.31.1
TEST_DATABASE_URL ?= postgres://cronphi:cronphi@localhost:5432/cronphi_test?sslmode=disable

.PHONY: run build test test-unit generate check-generated lint vuln fmt db-up migrate bootstrap web-install web-dev web-build web-test e2e loadtest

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
	for db in cronphi_test cronphi_e2e cronphi_load; do \
		docker compose exec -T postgres psql -U cronphi -tc "SELECT 1 FROM pg_database WHERE datname='$$db'" | grep -q 1 || \
		docker compose exec -T postgres createdb -U cronphi $$db; \
	done

migrate:
	go run ./cmd/server migrate up

bootstrap:      ## make bootstrap OUTLET="My Café" NAME="Owner" EMAIL=owner@example.com (asks for the password)
	@read -rsp "Admin password (min 10 chars): " pw; echo; \
	BOOTSTRAP_ADMIN_PASSWORD="$$pw" go run ./cmd/server bootstrap -outlet "$(OUTLET)" -admin-name "$(NAME)" -admin-email "$(EMAIL)"

web-install:
	cd web && npm ci

web-dev:        ## Vite dev server on :5173, proxying /api and /ws to the API on :8080
	cd web && npm run dev

web-build:      ## build web/dist (set WEB_DIR=web/dist to have the API serve it)
	cd web && npm run build

web-test:
	cd web && npm run typecheck && npm test

E2E_DATABASE_URL ?= postgres://cronphi:cronphi@localhost:5432/cronphi_e2e?sslmode=disable
e2e: web-build  ## browser end-to-end tests against E2E_DATABASE_URL (schema is dropped!)
	cd web && E2E_DATABASE_URL="$(E2E_DATABASE_URL)" npx playwright test

LOAD_DATABASE_URL ?= postgres://cronphi:cronphi@localhost:5432/cronphi_load?sslmode=disable
loadtest:       ## PRD 10.1 load test: 100 tables, 600 phones, 20 waiters, 6 KDS (schema of LOAD_DATABASE_URL is dropped!)
	LOAD_DATABASE_URL="$(LOAD_DATABASE_URL)" ./scripts/loadtest.sh $(ARGS)
