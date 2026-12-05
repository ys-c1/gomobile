GO ?= go

.PHONY: all test exp charts

all: test

test:
	$(GO) vet ./...
	$(GO) test ./...

exp:
	$(GO) run ./cmd/loccoldexp -out artifacts/data

charts:
	python3 analysis/plot.py
