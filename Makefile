GO ?= go

.PHONY: all test exp charts

all: test

test:
	$(GO) vet ./...
	$(GO) test ./...

# 现场还原实验：数据写到 artifacts/data/scene.json
exp:
	$(GO) run ./cmd/sceneexp

# 由实验数据出图到 artifacts/charts/
charts: exp
	python3 analysis/plot.py
