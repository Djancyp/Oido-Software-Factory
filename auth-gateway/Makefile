COMPOSE := docker compose -f ../docker-compose.dev.yml
SQLC    := docker run --rm -u $(shell id -u):$(shell id -g) -v $(CURDIR):/src -w /src sqlc/sqlc:1.30.0

.PHONY: sqlc migrate-up migrate-down migrate-new

sqlc:            ## regenerate internal/store from db/queries
	$(SQLC) generate

migrate-up:      ## apply all pending migrations
	$(COMPOSE) run --rm migrate up

migrate-down:    ## roll back ONE migration
	$(COMPOSE) run --rm migrate down 1

migrate-new:     ## make migrate-new name=add_sessions
	$(COMPOSE) run --rm -u $(shell id -u):$(shell id -g) migrate create -ext sql -dir /migrations -seq $(name)
