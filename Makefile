GO ?= go

.PHONY: build test lint

build:
	$(GO) build -trimpath -o bin/xfetch-social ./cmd/xfetch-social

test:
	$(GO) test ./...

lint:
	$(GO) vet ./...
