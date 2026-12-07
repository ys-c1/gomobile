GO ?= go

.PHONY: all test race chunkreport

all: test

test:
	$(GO) vet ./...
	$(GO) test ./...

race:
	$(GO) vet ./...
	$(GO) test -race ./...

# 大数组分片两版对照 + 尺寸扫描 + 协商/重传核对，产物在 artifacts/chunk/
chunkreport:
	$(GO) run ./cmd/chunkreport artifacts/chunk
