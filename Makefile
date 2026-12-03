GO ?= $(shell command -v go 2>/dev/null || echo /usr/local/go/bin/go)
WIN_LDFLAGS := -s -w -H windowsgui

.PHONY: all build build-web build-winres build-windows-bin build-windows vet vet-windows test dev-web clean

all: build

build-web:
	cd web && npm run build

build: build-windows

build-winres:
	cd cmd/desktop && $(GO) run github.com/tc-hib/go-winres@v0.3.3 make --in winres/winres.json --arch amd64

build-windows-bin: build-winres
	mkdir -p bin
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(GO) build -tags desktop,production -ldflags "$(WIN_LDFLAGS)" -o bin/testbench.exe ./cmd/desktop

build-windows: build-web build-windows-bin

vet:
	$(GO) vet ./...

vet-windows:
	GOOS=windows GOARCH=amd64 $(GO) vet -tags desktop ./cmd/desktop ./internal/...

test:
	$(GO) test -race -count=1 ./internal/...

dev-web:
	cd web && npm run dev

clean:
	rm -rf bin web/dist cmd/desktop/*.syso
