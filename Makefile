.PHONY: test test-integration vet fmt build build-all build-gateway build-logic build-dispatcher build-scheduler build-admin build-portal build-migrate build-bench tidy docker-up docker-down docker-up-distributed docker-down-distributed docker-build docker-build-all docker-build-gateway docker-build-logic docker-build-dispatcher docker-build-scheduler docker-build-admin docker-build-portal docker-build-migrate

BINARY := bin/neopush
BENCH_BINARY := bin/neopush-bench
IMAGE_REGISTRY ?= ghcr.io/oatapp
IMAGE_TAG ?= latest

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

build-all: build build-gateway build-logic build-dispatcher build-scheduler build-admin build-portal build-migrate build-bench

build-gateway:
	mkdir -p bin
	go build -trimpath -ldflags="-s -w" -o bin/gateway ./cmd/gateway

build-logic:
	mkdir -p bin
	go build -trimpath -ldflags="-s -w" -o bin/logic ./cmd/logic

build-dispatcher:
	mkdir -p bin
	go build -trimpath -ldflags="-s -w" -o bin/dispatcher ./cmd/dispatcher

build-scheduler:
	mkdir -p bin
	go build -trimpath -ldflags="-s -w" -o bin/scheduler ./cmd/scheduler

build-admin:
	mkdir -p bin
	go build -trimpath -ldflags="-s -w" -o bin/admin ./cmd/admin

build-portal:
	mkdir -p bin
	go build -trimpath -ldflags="-s -w" -o bin/portal ./cmd/portal

build-migrate:
	mkdir -p bin
	go build -trimpath -ldflags="-s -w" -o bin/migrate ./cmd/migrate

build-bench:
	mkdir -p bin
	go build -o $(BENCH_BINARY) ./cmd/bench

docker-up:
	docker compose -f deploy/docker-compose.yml up -d

docker-down:
	docker compose -f deploy/docker-compose.yml down

docker-up-distributed:
	docker compose -f deploy/compose/distributed.yml up -d --build

docker-down-distributed:
	docker compose -f deploy/compose/distributed.yml down

docker-build: docker-build-all docker-build-gateway docker-build-logic docker-build-dispatcher docker-build-scheduler docker-build-admin docker-build-portal docker-build-migrate

docker-build-all:
	docker build -f Dockerfile -t $(IMAGE_REGISTRY)/neopush:$(IMAGE_TAG) .

docker-build-gateway:
	docker build -f deploy/docker/gateway.Dockerfile -t $(IMAGE_REGISTRY)/neopush-gateway:$(IMAGE_TAG) .

docker-build-logic:
	docker build -f deploy/docker/logic.Dockerfile -t $(IMAGE_REGISTRY)/neopush-logic:$(IMAGE_TAG) .

docker-build-dispatcher:
	docker build -f deploy/docker/dispatcher.Dockerfile -t $(IMAGE_REGISTRY)/neopush-dispatcher:$(IMAGE_TAG) .

docker-build-scheduler:
	docker build -f deploy/docker/scheduler.Dockerfile -t $(IMAGE_REGISTRY)/neopush-scheduler:$(IMAGE_TAG) .

docker-build-admin:
	docker build -f deploy/docker/admin.Dockerfile -t $(IMAGE_REGISTRY)/neopush-admin:$(IMAGE_TAG) .

docker-build-portal:
	docker build -f deploy/docker/portal.Dockerfile -t $(IMAGE_REGISTRY)/neopush-portal:$(IMAGE_TAG) .

docker-build-migrate:
	docker build -f deploy/docker/migrate.Dockerfile -t $(IMAGE_REGISTRY)/neopush-migrate:$(IMAGE_TAG) .
