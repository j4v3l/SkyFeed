GO ?= go
STATION_ROOT ?= ../ADSB-NIX

.PHONY: build check fmt fmt-check govulncheck licenses preview preview-admin race release-check staticcheck test vet

build:
	mkdir -p bin
	$(GO) build -trimpath -o bin/skyfeed ./cmd/skyfeed
	$(GO) build -trimpath -o bin/skyfeed-agent ./cmd/skyfeed-agent

fmt:
	gofmt -w $$(find cmd internal test -name '*.go' -type f)

fmt-check:
	@test -z "$$(gofmt -l .)"

test:
	$(GO) test ./...

preview:
	SKYFEED_PREVIEW_OUT="$(CURDIR)/dist/skyfeed-preview.html" $(GO) test -count=1 -run '^TestCardPreview$$' ./internal/discord
	@echo "Open dist/skyfeed-preview.html in a browser"

# A temporary station with a test-only Discord adapter. No deployment or bot login.
preview-admin:
	@cd "$(STATION_ROOT)/web/station-dashboard" && \
	  test -x node_modules/.bin/playwright && \
	  grep -q SKYFEED_MANUAL_PREVIEW tests/skyfeed-socket.spec.ts || \
	  { echo "Set STATION_ROOT to a compatible ADSB-NIX checkout with dashboard dependencies installed." >&2; exit 1; }
	cd "$(STATION_ROOT)/web/station-dashboard" && npm run build && \
	  SKYFEED_TEST_SOURCE="$(CURDIR)" SKYFEED_MANUAL_PREVIEW=1 \
	  ./node_modules/.bin/playwright test tests/skyfeed-socket.spec.ts --reporter=line --output=test-results/local-preview

race:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

staticcheck:
	$(GO) tool staticcheck ./...

govulncheck:
	$(GO) tool govulncheck ./...

licenses:
	$(GO) tool go-licenses check ./cmd/skyfeed
	$(GO) tool go-licenses report ./cmd/skyfeed
	$(GO) tool go-licenses check ./cmd/skyfeed-agent
	$(GO) tool go-licenses report ./cmd/skyfeed-agent

release-check:
	@sh scripts/release-version.sh >/dev/null

check: fmt-check release-check test race vet staticcheck govulncheck licenses
