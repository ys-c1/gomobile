GO ?= go

.PHONY: all test measure

all: test

test:
	$(GO) vet ./...
	$(GO) test ./...

measure:
	$(GO) run ./cmd/gomobile measure
