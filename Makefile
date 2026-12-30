# Makefile for jokod - a slim, token-saving coding agent in Go

.PHONY: all build vet test clean mod-tidy fmt lint

# Variables
MOD := github.com/josuebrunel/jokod
BIN := jokod

all: build

build:
	go build ./...

vet:
	go vet ./...

test:
	go test ./...

# Modulo management
mod-tidy:
	go mod tidy

# Clean
clean:
	rm -f $(BIN)
	rm -rf ./.jokod/.out/
	rm -f ./.jokod/

# Format
fmt:
	gofmt -w .

# Lint (basic)
lint:
	go vet ./...

# Run the project
run: build
	./$(BIN)