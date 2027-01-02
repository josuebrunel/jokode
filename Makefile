# Makefile for jokod - a slim, token-saving coding agent in Go

.PHONY: all build vet test test-race clean mod-tidy fmt fmt-check lint run

# Variables
BIN ?= jokod
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/josuebrunel/jokod/internal/cli.Version=$(VERSION)

all: build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o $(BIN) .

vet:
	go vet ./...

test:
	go test ./...

test-race:
	go test -race ./...

# Module management
mod-tidy:
	go mod tidy

# Clean build outputs and project-local artifacts
clean:
	rm -f $(BIN)
	rm -rf dist
	rm -rf ./.jokod

# Format
fmt:
	gofmt -w .

fmt-check:
	@files=$$(gofmt -l .); \
	if [ -n "$$files" ]; then echo "gofmt needed:"; echo "$$files"; exit 1; fi

# Lint
lint: vet fmt-check

# Run the project
run: build
	./$(BIN)
