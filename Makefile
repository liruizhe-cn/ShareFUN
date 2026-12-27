.PHONY: test test-go test-web build build-web build-demo run clean

GO ?= go
GOCACHE ?= /tmp/sharefun-gocache

test: test-web test-go

test-web:
	cd web && npm test

test-go:
	CGO_ENABLED=0 GOCACHE=$(GOCACHE) $(GO) test -buildvcs=false ./...

build-web:
	cd web && npm run build

build-demo:
	cd web && VITE_DEMO_MODE=1 VITE_BASE_PATH=/ShareFUN/ VITE_OUT_DIR=dist-pages npm run build

build: build-web
	CGO_ENABLED=0 GOCACHE=$(GOCACHE) $(GO) build -trimpath -buildvcs=false -o bin/sharefun ./cmd/sharefun

run: build
	./bin/sharefun serve

clean:
	rm -rf bin web/dist web/dist-pages web/dist-demo
