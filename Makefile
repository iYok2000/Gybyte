SHELL := /bin/zsh
API := apps/api
WEB := apps/web
ENV := set -a; [ -f .env ] && source ./.env; set +a;

.PHONY: up down migrate-up migrate-down migrate-version seed api worker web build lint

up:            ## start Postgres, Redis, MinIO
	docker compose up -d --wait

down:
	docker compose down

migrate-up:
	docker compose run --rm migrate up

migrate-down:  ## roll back ONE migration (drops its tables and data)
	docker compose run --rm migrate down 1

migrate-version:
	docker compose run --rm migrate version

seed:          ## make seed ARGS="-email you@example.com -password '...'"
	cd $(API) && $(ENV) go run ./cmd/seed $(ARGS)

api:
	cd $(API) && $(ENV) go run ./cmd/api

worker:
	cd $(API) && $(ENV) go run ./cmd/worker

web:
	cd $(WEB) && npm run dev

build:
	cd $(API) && go vet ./... && go build -o bin/ ./cmd/...
	cd $(WEB) && npm run build

lint:
	cd $(API) && gofmt -l . && go vet ./...
	cd $(WEB) && npm run lint
