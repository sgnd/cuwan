# Common tasks. Run `make help` to list them.
BIN := bin/cuwan
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/sgnd/cuwan/internal/cli.Version=$(VERSION)
# -p limits compile parallelism (modernc.org/sqlite is memory-heavy on first build)
GOBUILD := CGO_ENABLED=0 go build -p 2 -trimpath -ldflags "$(LDFLAGS)"

.PHONY: help build install test race testnet lint security dist clean

PLATFORMS := darwin/amd64 darwin/arm64 linux/amd64 linux/arm64

help: ## Show this help
	@grep -E '^[a-z0-9-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-15s %s\n", $$1, $$2}'

build: ## Build ./bin/cuwan (CGO_ENABLED=0)
	$(GOBUILD) -o $(BIN) ./cmd/cuwan

install: ## Install cuwan into $$GOPATH/bin
	CGO_ENABLED=0 go install -p 2 -ldflags "$(LDFLAGS)" ./cmd/cuwan

test: ## Fast unit tests
	CGO_ENABLED=0 go test -p 2 ./...

race: ## Unit tests with the race detector (needs a C compiler)
	CGO_ENABLED=1 go test -race -p 2 ./...

testnet: ## Testnet round trips; each runs only with its keys set (see the test files)
	CGO_ENABLED=0 go test -count=1 -run Testnet -v ./internal/exchangex/binance ./internal/exchangex/hyperliquid

lint: ## gofmt check and go vet
	@test -z "$$(gofmt -l cmd internal scripts)" || { gofmt -l cmd internal scripts; echo "run gofmt -w cmd internal scripts"; exit 1; }
	CGO_ENABLED=0 go vet ./...

security: ## Known vulnerabilities in the code and its modules (govulncheck)
	# An exact version, so CI runs the tool that was checked, not whatever is newest; raise it by hand.
	go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...

dist: ## Build release archives and checksums.txt for macOS and Linux into ./dist
	rm -rf dist && mkdir -p dist
	@for p in $(PLATFORMS); do \
	  os=$${p%/*}; arch=$${p#*/}; name=cuwan_$${os}_$${arch}; \
	  mkdir -p dist/$$name && \
	  echo "  $$name" && GOOS=$$os GOARCH=$$arch $(GOBUILD) -o dist/$$name/cuwan ./cmd/cuwan && \
	  cp LICENSE README.md dist/$$name/ && \
	  tar -czf dist/$$name.tar.gz -C dist/$$name . && \
	  rm -rf dist/$$name || exit 1; \
	done
	@expected=$$(set -- $(PLATFORMS); echo $$#); \
	got=$$(ls dist/*.tar.gz 2>/dev/null | wc -l | tr -d ' '); \
	[ "$$got" = "$$expected" ] || { echo "dist: expected $$expected archives, got $$got"; exit 1; }
	@# the first line names the release, so its signature covers the version
	cd dist && { echo "cuwan-release $(VERSION) $$(date -u +%Y-%m-%d)"; sha256sum *.tar.gz 2>/dev/null || shasum -a 256 *.tar.gz; } > checksums.txt

clean: ## Remove build output
	rm -rf bin/ dist/
