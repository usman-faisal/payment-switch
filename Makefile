.PHONY: up down test e2e bench kind-test proto

.env:
	./scripts/generate-env.sh

up: .env
	docker compose up -d --build --wait

down:
	docker compose down -v

test:
	go vet ./...
	go test -race ./...

e2e: .env
	set -a; . ./.env; set +a; go test -tags e2e -count=1 -v ./test

bench: .env
	set -a; . ./.env; set +a; go run ./cmd/bench

kind-test:
	./scripts/kind-test.sh

proto:
	buf lint
	buf generate
