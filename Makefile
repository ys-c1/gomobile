GO ?= go

.PHONY: all test bench

all: test

test:
	$(GO) vet ./...
	$(GO) test ./...

# 离线资源包内容指纹增量证据基准：生成约 200MiB 三版本资源树，
# 实测整包 vs 增量体积差（约 6x）与离线首启耗时，产物在 artifacts/。
bench:
	$(GO) run ./cmd/offlinebench
