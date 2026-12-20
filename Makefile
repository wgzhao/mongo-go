BINARY := mongo-go
PKG := ./cmd/mongo-go
# Derive version from git tags (strip leading "v" so tag vX.Y.Z builds as X.Y.Z).
VERSION ?= $(shell { git describe --tags --always --dirty 2>/dev/null || echo dev; } | sed 's/^v//')
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
BUILD_TIME ?= $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
LDFLAGS := -s -w \
	-X main.version=$(VERSION) \
	-X main.commit=$(COMMIT) \
	-X main.buildTime=$(BUILD_TIME)

.PHONY: all tidy build build-wasm install test test-integration lint clean

all: build

tidy:
	go mod tidy

build:
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) $(PKG)

build-wasm:
	mkdir -p docs/wasm
	GOOS=js GOARCH=wasm go build -ldflags="-s -w" -o docs/wasm/sql.wasm ./cmd/sql-wasm
	@GOROOT=$$(go env GOROOT); \
	if [ -f "$$GOROOT/lib/wasm/wasm_exec.js" ]; then \
		cp "$$GOROOT/lib/wasm/wasm_exec.js" docs/wasm/wasm_exec.js; \
	else \
		cp "$$GOROOT/misc/wasm/wasm_exec.js" docs/wasm/wasm_exec.js; \
	fi

install:
	CGO_ENABLED=0 go install -ldflags "$(LDFLAGS)" $(PKG)

test:
	go test -v -race ./...

test-integration:
	go test -v -race -tags=integration ./...

clean:
	rm -rf bin dist _site docs/wasm
