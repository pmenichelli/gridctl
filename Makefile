BINARY    := gridctl
REPO      := pmenichelli/gridctl
VERSION   ?= dev
PLATFORMS := darwin_arm64 darwin_amd64
LDFLAGS   := -ldflags="-s -w -X main.version=$(VERSION)"

test:
	go vet ./...
	go test ./...

# One binary per platform, in bin/<os>_<arch>/gridctl. Always rebuilt, so a
# different VERSION never leaves a stale binary; Go's cache keeps it quick.
build:
	@for p in $(PLATFORMS); do \
	  echo "building $$p"; \
	  CGO_ENABLED=0 GOOS=$${p%_*} GOARCH=$${p#*_} go build -trimpath $(LDFLAGS) -o bin/$$p/$(BINARY) . || exit 1; \
	done

# Publishes bin/gridctl_<os>_<arch>.tar.gz to a GitHub release with grm, which
# then installs it with: grm install pmenichelli/gridctl
# Needs a token: GITHUB_TOKEN=$$(gh auth token) make release VERSION=v1.2.3
release: release-check test build
	@for p in $(PLATFORMS); do \
	  COPYFILE_DISABLE=1 tar -czf bin/$(BINARY)_$$p.tar.gz -C bin/$$p $(BINARY) || exit 1; \
	done
	grm release $(REPO) -t $(VERSION) $(PLATFORMS:%=-f bin/$(BINARY)_%.tar.gz)
	git fetch -q --tags origin

# GitHub creates the release's tag from main, so main must hold what we build.
release-check:
	@echo "$(VERSION)" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$$' || \
	  { echo "set VERSION, for example: make release VERSION=v0.1.0"; exit 1; }
	@test -z "$$(git status --porcelain)" || { echo "commit your changes first"; exit 1; }
	@git fetch -q origin main && test "$$(git rev-parse HEAD)" = "$$(git rev-parse origin/main)" || \
	  { echo "push main first: the release is tagged from GitHub's main"; exit 1; }
	@test -z "$$(git ls-remote --tags origin $(VERSION))" || { echo "$(VERSION) is already released"; exit 1; }
	@test -n "$$GITHUB_TOKEN" || { echo 'set a token: GITHUB_TOKEN=$$(gh auth token) make release ...'; exit 1; }

clean:
	rm -rf bin/

.PHONY: test build release release-check clean
