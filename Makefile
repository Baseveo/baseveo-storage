.PHONY: build test lint check

build:
	go build -o bin/storage ./cmd/storage

test:
	go test -race ./...

lint:
	golangci-lint run ./...

check: lint test build
