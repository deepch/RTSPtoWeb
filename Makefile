GO ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
CONFIG ?= config.json
IMAGE ?= rtsptoweb:local
BIN := bin/rtsptoweb

.PHONY: build run check test vet parity docker
build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-X main.version=$(VERSION)" -o $(BIN) ./cmd/rtsptoweb

run: build
	$(BIN) --config "$(CONFIG)"

check: build
	$(BIN) --config "$(CONFIG)" --check

test:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

parity: build
	cd test/parity && PARITY_BIN="$(CURDIR)/$(BIN)" PARITY_MODE=refactor $(GO) test -tags parity -count=1 ./...

docker:
	docker build --build-arg VERSION="$(VERSION)" -t "$(IMAGE)" .
