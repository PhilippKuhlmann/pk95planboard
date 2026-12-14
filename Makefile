# PK95 PlanBoard – development and release helpers.
#   make test | vet | fmt | check | build | demo | release

GO      ?= go
VERSION ?= $(patsubst v%,%,$(shell git describe --tags --always --dirty 2>/dev/null || echo dev))
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all test vet fmt check build release demo clean

all: check test build

test:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -w .

# What CI checks besides the tests; vetted for Linux too (the update helper).
check: vet
	GOOS=linux $(GO) vet ./...
	@files="$$(gofmt -l .)"; if [ -n "$$files" ]; then echo "not gofmt-formatted:"; echo "$$files"; exit 1; fi
	node --check internal/web/static/planboard.js
	sh -n deploy/install.sh

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o pk95planboard .

# Signed release for the self-update: make release VERSION=0.1.0 NOTES=notes.md → dist/release/.
# The key stays on the developer machine (pk95planboard-release keygen); publishing is a separate
# step: gh release create vX.Y.Z dist/release/* --notes-file notes.md
RELEASE_KEY ?= $(HOME)/.config/pk95planboard/release.key
release: check test
	@echo "$(VERSION)" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$$' || { echo "VERSION=X.Y.Z is missing"; exit 1; }
	rm -rf dist/release
	mkdir -p dist/release
	@set -e; for arch in amd64 arm64; do \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o dist/release/pk95planboard-linux-$$arch .; \
	done
	cp deploy/install.sh dist/release/
	$(GO) run ./cmd/pk95planboard-release sign -version $(VERSION) -key "$(RELEASE_KEY)" $(if $(NOTES),-notes "$(NOTES)") dist/release
	@ls -l dist/release

# Demo with sample data: http://127.0.0.1:8095 (demo / pk95-demo-2026).
demo:
	PK95_DEMO=1 PK95PLANBOARD_LISTEN=127.0.0.1:8095 $(GO) run -ldflags "-X main.version=$(VERSION)" .

clean:
	rm -rf dist pk95planboard
