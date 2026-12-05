APP ?= iot-analytics
VERSION ?= dev
COMMIT ?= none
IMAGE ?= iot-analytics:local
GO ?= go

.PHONY: fmt vet test race bench stats build docker compose-up compose-down load k8s-up k8s-down clean

fmt:
	$(GO) fmt ./...
	gofmt -w cmd internal

vet:
	$(GO) vet ./...

test:
	$(GO) test ./... -count=1

race:
	CGO_ENABLED=1 $(GO) test -race ./... -count=1

bench:
	$(GO) test ./internal/analytics -run '^$$' -bench . -benchmem -count=3

stats:
	$(GO) run ./cmd/statscheck -points 10000 -seed 42 -noise 4 -anomaly-rate 0.01

build:
	$(GO) build -trimpath -ldflags="-s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)" -o bin/server ./cmd/server
	$(GO) build -trimpath -ldflags="-s -w" -o bin/loadgen ./cmd/loadgen

docker:
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) -t $(IMAGE) .

compose-up:
	docker compose up -d --build

compose-down:
	docker compose down

load:
	$(GO) run ./cmd/loadgen -url http://127.0.0.1:18080/metrics -rate 1000 -duration 5m -workers 64 -output docs/results/load-local.json

k8s-up:
	pwsh ./scripts/deploy-k8s.ps1

k8s-down:
	pwsh ./scripts/teardown-k8s.ps1

clean:
	rm -rf bin coverage.out
