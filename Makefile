GO  ?= go
NPM ?= npm

.PHONY: all build web clean-web dev dev-web dev-daemon test test-race vet fmt tidy clean

all: build

## build: the frontend, then the binary with it embedded.
build: web
	$(GO) build -o bin/taildeploy ./cmd/taildeploy

## web: clear the previous frontend build, then build it into internal/web/dist.
web: clean-web
	cd web && $(NPM) ci --no-fund --no-audit && $(NPM) run build

## clean-web: drop the previous frontend build, keeping the committed placeholder.
##
## vite's emptyOutDir is false so the placeholder survives a build, which means
## each build's hashed assets accumulate rather than being replaced -- and
## //go:embed all:dist bakes every one of them into the binary. Clearing the
## previous output first is what keeps a shipped binary to the current UI: a
## plain rebuild here left twelve stale bundles embedded.
clean-web:
	rm -rf internal/web/dist/assets internal/web/dist/index.html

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

clean: clean-web
	rm -rf bin
	rm -f web/tsconfig.tsbuildinfo

help:
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## /  /'
