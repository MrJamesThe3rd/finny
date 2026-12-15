DATABASE_URL ?= postgres://finny:secret@localhost:5432/finny?sslmode=disable
GOOSE        := go run github.com/pressly/goose/v3/cmd/goose@v3.28.0
SQLC         := go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1

.PHONY: dev start stop logs seed run build test migrate-up migrate-down lint mock sqlc seed-user

# First run: create .env, start Postgres + API (migrations apply on start), seed the admin.
dev: start seed
	@echo ""
	@echo "API:     http://localhost:8080/api/v1"
	@echo "Swagger: http://localhost:8081"
	@echo "Login:   $$(grep ^SEED_USERNAME .env | cut -d= -f2) / $$(grep ^SEED_PASSWORD .env | cut -d= -f2)"
	@echo "Web:     cd ../finny-web && npm install && npm run dev"

# Created once from the example with a fresh JWT secret; never overwritten.
.env:
	@sed "s|^AUTH_JWTSECRET=$$|AUTH_JWTSECRET=$$(openssl rand -hex 32)|" .env.example > .env
	@echo "created .env with a generated AUTH_JWTSECRET"

start: .env
	docker compose up -d --build --wait db api swagger

stop:
	docker compose down

logs:
	docker compose logs -f api

# Seeds the admin inside the compose network.
seed: .env
	docker compose run --rm api ./finny-seed

# Runs the API on the host against the compose database.
run: .env
	@set -a && . ./.env && set +a && go run ./cmd/api

# Seeds the admin from the host against the compose database.
seed-user: .env
	@set -a && . ./.env && set +a && go run ./cmd/seed

build:
	go build -o bin/api ./cmd/api

test:
	go test -v ./...

migrate-up:
	$(GOOSE) -dir migrations postgres "$(DATABASE_URL)" up

migrate-down:
	$(GOOSE) -dir migrations postgres "$(DATABASE_URL)" down

lint:
	go vet ./...
	gci write -s standard -s default -s "prefix(github.com/MrJamesThe3rd/finny)" . --skip-vendor
	gofumpt -l -w .
	wsl -fix ./... 2> /dev/null || true
	golangci-lint run
	go fmt ./... # This runs last to ensure comment lines have leading spaces

mock:
	go generate ./...

# Regenerates the sqlc stores from sqlc.yaml. The first run builds sqlc,
# which takes a minute or two.
sqlc:
	$(SQLC) generate
