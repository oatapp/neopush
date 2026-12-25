.PHONY: test test-integration vet fmt build build-bench tidy docker-up docker-down sqlc

BINARY := bin/neopush
BENCH_BINARY := bin/neopush-bench

test:
	go test -race -shuffle=on -count=1 ./...

test-integration:
	go test -race -tags=integration -count=1 ./...

vet:
	go vet ./...

fmt:
	gofmt -s -w .

tidy:
	go mod tidy
	go mod verify

build:
	mkdir -p bin
	go build -o $(BINARY) ./cmd/neopush

build-bench:
	mkdir -p bin
	go build -o $(BENCH_BINARY) ./cmd/bench

docker-up:
	docker compose -f deploy/docker-compose.yml up -d

docker-down:
	docker compose -f deploy/docker-compose.yml down

sqlc:
	sqlc generate -f sqlc.yaml
