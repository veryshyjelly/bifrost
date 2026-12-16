.PHONY: check fmt-check fmt vet test audit spec-check compose-check helm-check generate generate-check configure up down logs update-providers
# Static checks, race tests and generation validation do not start a live bridge.
check: fmt-check vet test audit compose-check generate-check
fmt-check:
	@test -z "$$(gofmt -l cmd internal migrations)" || { gofmt -l cmd internal migrations; exit 1; }
fmt:
	gofmt -w cmd internal migrations
vet:
	go vet ./... $(LAB_PACKAGE)
test:
	go test -race ./...
	# SDK version discovery sees other schemas in the same test database.
	go test -race $(LAB_PACKAGE)
audit:
	go run ./cmd/repository-check
spec-check:
	openspec validate --all --strict --no-interactive
compose-check:
	docker compose -p bifrost-go --env-file .go.env.example config --quiet

helm-check:
	helm lint deploy/helm/native-lab --strict
	python3 -B deploy/helm/native-lab/test_chart.py
	helm lint deploy/helm/native-preflight --strict
	python3 -B deploy/helm/native-preflight/test_chart.py
	helm lint deploy/helm/bifrost --strict --set phase=run
	python3 -B deploy/helm/chart_test.py
	python3 -B deploy/transfer/transfer_assets_test.py
	sh -n deploy/transfer/restore-volumes.sh

generate:
	go tool sqlc generate
generate-check:
	go tool sqlc diff
configure:
	go run ./cmd/bifrost configure
# Explicit project/env selection avoids inheriting the existing installation's .env.
COMPOSE = docker compose -p bifrost-go --env-file .go.env
up:
# Bring storage up and apply schema before starting provider/bridge processes.
	$(COMPOSE) build
	$(COMPOSE) up -d postgres redis
	$(COMPOSE) --profile tools run --rm migrate
	$(COMPOSE) up -d bifrost openwa telegram-api
down:
	$(COMPOSE) down
logs:
	$(COMPOSE) logs -f bifrost openwa

.PHONY: deps-outdated update-deps deps-check
deps-outdated:
	@sh scripts/go-deps.sh preview
update-deps:
	@sh scripts/go-deps.sh update
deps-check:
	go mod tidy -diff
	go mod verify

# Resolve current stable module releases independently from the OpenWA gateway tag.
update-providers:
	go get github.com/veryshyjelly/OpenWA/sdk/go@latest github.com/go-telegram/bot@latest
	go mod tidy

# Opt-in candidate acceptance gate, independent of the production OpenWA checks.
.PHONY: whatsmeow-write-check
whatsmeow-write-check:
	@test -n "$$BIFROST_TEST_DATABASE_URL" || { echo 'Set BIFROST_TEST_DATABASE_URL to a disposable PostgreSQL instance for the crash checks.' >&2; exit 1; }
	sh scripts/whatsmeow-write-check.sh

.PHONY: whatsmeow-admission-check
whatsmeow-admission-check:
	@test -n "$$BIFROST_TEST_DATABASE_URL" || { echo 'Set BIFROST_TEST_DATABASE_URL to a disposable PostgreSQL instance for the admission checks.' >&2; exit 1; }
	sh scripts/whatsmeow-write-check.sh --admission -run '^Test(Inbound|Inbox)'

# Standalone manual lab, explicitly excluded from production package discovery.
LAB_PACKAGE = ./internal/providers/whatsmeow/testdata/lab
.PHONY: whatsmeow-lab whatsmeow-lab-check
whatsmeow-lab:
	mkdir -p bin
	go build -mod=readonly -o bin/whatsmeow-lab $(LAB_PACKAGE)

whatsmeow-lab-check: whatsmeow-admission-check
	go test -mod=readonly -race -count=1 $(LAB_PACKAGE)

.PHONY: whatsmeow-store-check
whatsmeow-store-check:
	@test -n "$$BIFROST_TEST_PG_BIN" || { echo 'Set BIFROST_TEST_PG_BIN to a local PostgreSQL bin directory containing initdb and pg_ctl.' >&2; exit 1; }
	go test -mod=readonly -race -count=1 ./internal/providers/whatsmeow/devicestore
