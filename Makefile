BINARY   := zbx-partman
MODULE   := github.com/neogan74/zbx-partman
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  := -ldflags "-s -w -X main.version=$(VERSION)"

DESTDIR  ?=
PREFIX   ?= /usr/local
BINDIR   := $(DESTDIR)$(PREFIX)/bin

.PHONY: all build test lint clean install

all: build

build:
	go build $(LDFLAGS) -o $(BINARY) ./cmd/zbx-partman

test:
	go test ./...

lint:
	go vet ./...

clean:
	rm -f $(BINARY)

install: build
	install -d $(BINDIR)
	install -m 0755 $(BINARY) $(BINDIR)/$(BINARY)

# Cross-compile for Linux targets (used by CI release workflow)
build-linux-amd64:
	GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o dist/$(BINARY)-linux-amd64 ./cmd/zbx-partman

build-linux-arm64:
	GOOS=linux GOARCH=arm64 go build $(LDFLAGS) -o dist/$(BINARY)-linux-arm64 ./cmd/zbx-partman

dist: build-linux-amd64 build-linux-arm64
