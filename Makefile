BINARY := $(shell sed -n 's/.*Name = "\(.*\)"/\1/p' internal/app/name.go)
PKG := gitlab.com/yagizkambak/glabby
VERSION ?= dev
LDFLAGS := -X $(PKG)/internal/app.Version=$(VERSION)

.PHONY: build test lint run tidy

build:
	go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/$(BINARY)

test:
	go test -race ./...

lint:
	golangci-lint run

run:
	go run ./cmd/$(BINARY) $(ARGS)

tidy:
	go mod tidy
