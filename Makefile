GO ?= $(shell command -v go 2>/dev/null || echo $(CURDIR)/.tools/go/bin/go)
GOPATH ?= $(CURDIR)/.tools/gopath
GOCACHE ?= $(CURDIR)/.tools/gocache
export GOPATH GOCACHE

.PHONY: backend web-install web-dev web-build web-typecheck build tidy test test-integration check

backend:
	$(GO) run ./cmd/printd

web-install:
	cd web && pnpm install

web-dev:
	cd web && pnpm dev

web-build:
	cd web && pnpm build

web-typecheck:
	cd web && pnpm typecheck

build:
	cd web && pnpm build
	$(GO) build -o printd ./cmd/printd

tidy:
	$(GO) mod tidy

test:
	$(GO) test ./...

test-integration:
	./scripts/integration_test.sh

check: test web-typecheck web-build
