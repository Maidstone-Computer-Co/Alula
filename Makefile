.PHONY: build test

build:
	go build -o bin/git-alula ./cmd/git-alula

test:
	go test ./...
