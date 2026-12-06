GO ?= go

.PHONY: all test report

all: test

test:
	$(GO) vet ./...
	$(GO) test ./...

report:
	$(GO) run ./cmd/sensorbench
