GO ?= go
BIN := bin
DIST := dist
VERSION := 0.1.0
LDFLAGS := -s -w
TARGETS := linux-amd64 linux-arm64 windows-amd64 darwin-amd64 darwin-arm64

.PHONY: all build test vet clean dist

all: build

build:
	mkdir -p $(BIN)
	$(GO) build -trimpath -o $(BIN)/rudad ./cmd/rudad
	$(GO) build -trimpath -o $(BIN)/rudacli ./cmd/rudacli
	$(GO) build -trimpath -o $(BIN)/rudaminer ./cmd/rudaminer
	$(GO) build -trimpath -o $(BIN)/ruda-miner ./cmd/rudacpu
	$(GO) build -trimpath -o $(BIN)/rudapool ./cmd/rudapool

test:
	$(GO) test ./...
	cd tg && python3 -m unittest -v test_bot

vet:
	$(GO) vet ./...

clean:
	rm -rf $(BIN) $(DIST)

dist:
	@set -e; for t in $(TARGETS); do \
		os=$${t%%-*}; arch=$${t##*-}; dir=$(DIST)/ruda-$$t; \
		mkdir -p $$dir; \
		ext=""; [ "$$os" = "windows" ] && ext=".exe"; \
		echo "building $$t"; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $$dir/rudad$$ext ./cmd/rudad; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $$dir/rudacli$$ext ./cmd/rudacli; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $$dir/rudaminer$$ext ./cmd/rudaminer; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $$dir/ruda-miner$$ext ./cmd/rudacpu; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $$dir/rudapool$$ext ./cmd/rudapool; \
		cp README.md $$dir/; \
		tar -C $(DIST) -czf $(DIST)/ruda-$$t.tar.gz ruda-$$t; \
	done
	@echo "artifacts in $(DIST)/"
