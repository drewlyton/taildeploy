GO  ?= go
NPM ?= npm

.PHONY: all build web dev dev-web dev-daemon test test-race vet fmt tidy clean

all: build

## build: the frontend, then the binary with it embedded.
build: web
	$(GO) build -o bin/taildeploy ./cmd/taildeploy

## web: install and build the frontend into internal/web/dist.
web:
	cd web && $(NPM) ci --no-fund --no-audit && $(NPM) run build

## test: Go tests. Does not need Node.
test:
	$(GO) test ./...

## test-race: as above, under the race detector.
test-race:
	$(GO) test -race ./...

## vet: Go vet, for both the production and the dev build.
vet:
	$(GO) vet ./...
	$(GO) vet -tags dev ./...

## fmt: gofmt.
fmt:
	$(GO) fmt ./...

tidy:
	$(GO) mod tidy

## dev: Vite with hot reloading, and the daemon with -tags dev against it.
##
## The daemon serves the API and proxies everything else to Vite, so the browser
## only ever talks to one origin, exactly as in production.
dev:
	@echo "Vite on :5173, daemon on :8080. Ctrl-C stops both."
	@trap 'kill 0' INT TERM; \
	 ( cd web && $(NPM) run dev ) & \
	 $(GO) run -tags dev ./cmd/taildeploy serve

## dev-web / dev-daemon: the same two processes, for separate terminals.
dev-web:
	cd web && $(NPM) run dev

dev-daemon:
	$(GO) run -tags dev ./cmd/taildeploy serve

clean:
	rm -rf bin
	rm -rf internal/web/dist/assets internal/web/dist/index.html
	rm -f web/tsconfig.tsbuildinfo

help:
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## /  /'
