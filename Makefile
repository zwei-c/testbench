GO ?= $(shell command -v go 2>/dev/null || echo /usr/local/go/bin/go)
WAILS3 ?= ./scripts/wails3.sh
VERSION ?= 0.4.1
CLEAN_VERSION := $(patsubst v%,%,$(VERSION))

.PHONY: all build build-web build-windows-bin build-windows bindings vet vet-windows test test-web dev dev-web clean

all: build

build-web:
	cd frontend && npm run build

build: build-windows

bindings:
	./scripts/wails3-bindings.sh

build-windows-bin:
	$(WAILS3) task build BUILD_VERSION=$(CLEAN_VERSION) ARCH=amd64

build-windows: build-windows-bin

vet:
	$(GO) vet ./...

vet-windows:
	GOOS=windows GOARCH=amd64 $(GO) vet -tags production ./...

test:
	$(GO) test -race -count=1 ./...

test-web:
	cd frontend && npm test

dev:
	$(WAILS3) dev -config ./build/config.yml

dev-web:
	cd frontend && npm run dev

clean:
	rm -rf bin frontend/dist *.syso
