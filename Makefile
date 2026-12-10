.PHONY: all build build-web build-go test test-web check race clean run demo

# The release tag, e.g. v0.3.0 (or v0.3.0-4-gabc1234 between tags); "dev" without git.
# Override with `make VERSION=v0.3.0`; an unrelated VERSION environment variable is ignored.
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/parabol123654/velo/internal/version.Version=$(VERSION)

all: build

build-web:
	cd web && npm ci --no-audit --no-fund && npm run build

build-go:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o velo ./cmd/velo

build: build-web build-go

test:
	CGO_ENABLED=0 go test ./... -v

test-web:
	cd web && npm test

# Every check a pull request needs, except race (it needs cgo and a C compiler).
check: build
	go vet ./...
	@# New files count too, before they are committed (tracked files deleted from the tree do not).
	@unformatted="$$(gofmt -l $$(git ls-files --cached --others --exclude-standard '*.go' | while read -r f; do [ -f "$$f" ] && echo "$$f"; done))"; \
	if [ -n "$$unformatted" ]; then echo "Run gofmt -w on:"; echo "$$unformatted"; exit 1; fi
	@# Actions run at a commit, images at a digest: a moved tag cannot change what CI and releases run.
	@test -f Dockerfile || { echo "The pin check reads ./Dockerfile, which is missing"; exit 1; }
	@unpinned="$$(grep -nE '^[[:space:]-]*uses:' .github/workflows/*.y*ml | grep -vE 'uses: [^ ]+@[0-9a-f]{40}( |$$)'; grep -niHE '^[[:space:]]*FROM[[:space:]]' Dockerfile | grep -v '@sha256:[0-9a-f]\{64\}')"; \
	if [ -n "$$unpinned" ]; then echo "Pin these by commit SHA (actions) or digest (images):"; echo "$$unpinned"; exit 1; fi
	CGO_ENABLED=0 go test ./...
	cd web && npm test

# -race makes bcrypt and SQLite slow: internal/db alone passed the default
# 10-minute test timeout on CI (#67), so allow more.
race: build-web
	CGO_ENABLED=1 go test -race -timeout 30m ./...

run: build
	./velo serve --addr :8080 --data ./data

# A throwaway server with a sample project (demo/demo.json); Ctrl-C deletes it.
demo: build
	sh ./scripts/demo.sh

clean:
	rm -f velo velo.exe
	rm -rf web/node_modules
