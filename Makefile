GO ?= go

.PHONY: all test exp plot bench

all: test

test:
	$(GO) vet ./...
	$(GO) test ./...

# 已读同步两版对照实验：生成 artifacts/data/readsync.json
exp:
	$(GO) run ./cmd/readsyncexp

# 由实验 JSON 生成 artifacts/charts 三张图
plot:
	python3 analysis/plot.py

# 已读同步热路径基准（重复点击 / 首次已读 / 拉取）
bench:
	$(GO) test ./internal/readsync -bench=. -run=^$$ -benchmem
