BINARY  := tug
PKG     := github.com/williamug/tugdb
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X $(PKG)/internal/app.Version=$(VERSION)

.PHONY: build test test-integration vet fmt dev-db dev-db-down clean

build:
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/$(BINARY)

test:
	go test ./...

test-integration:
	go test -tags integration -count=1 ./...

vet:
	go vet ./...
	gofmt -l . | (! grep .)

fmt:
	gofmt -w .

dev-db:
	docker compose up -d --wait

dev-db-down:
	docker compose down -v

clean:
	rm -rf bin
