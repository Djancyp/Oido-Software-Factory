COMPOSE := docker compose -f ../docker-compose.dev.yml
# mounts the repo root: schema includes ../auth-gateway/db/migrations
SQLC    := docker run --rm -u $(shell id -u):$(shell id -g) -v $(abspath $(CURDIR)/..):/src -w /src/factory sqlc/sqlc:1.30.0

.PHONY: sqlc migrate-up migrate-down migrate-new osf

sqlc:            ## regenerate internal/store from db/queries
	$(SQLC) generate

migrate-up:      ## apply all pending factory migrations
	$(COMPOSE) run --rm factory-migrate up

migrate-down:    ## roll back ONE factory migration
	$(COMPOSE) run --rm factory-migrate down 1

migrate-new:     ## make migrate-new name=add_x
	$(COMPOSE) run --rm -u $(shell id -u):$(shell id -g) factory-migrate create -ext sql -dir /migrations -seq $(name)

osf:             ## build the developer CLI / MCP server into ./bin/osf
	CGO_ENABLED=0 go build -o bin/osf ./cmd/osf
