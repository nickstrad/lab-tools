# Makefile for labexp (continuous experiment runner)
#
# All Go builds use CGO_ENABLED=0 (pure-Go modernc.org/sqlite).
# Targets avoid leaving generated binaries inside the git working tree unless
# explicitly built into bin/ (gitignored) or installed to ~/.local/bin.

SHELL := /usr/bin/env bash
.SHELLFLAGS := -euo pipefail -c

BIN_NAME ?= labexp
INSTALL_DIR ?= $(HOME)/.local/bin
BUILD_DIR ?= $(CURDIR)/.build
FUZZTIME ?= 3s
# Version stamped into the binary (labexp version); falls back to the embedded
# vcs.revision when empty.
VERSION ?= $(shell git describe --always --dirty --abbrev=12 2>/dev/null)
LDFLAGS := -X github.com/nickstrad/lab-tools/labexp/internal/version.Version=$(VERSION)

.PHONY: help build install test test-race test-adversarial vet fuzz cross-build check quickstart clean

help:
	@echo "labexp targets:"
	@echo "  make build            Build $(BIN_NAME) into $(BUILD_DIR)/$(BIN_NAME) (CGO_ENABLED=0)"
	@echo "  make install          Install $(BIN_NAME) into $(INSTALL_DIR)/$(BIN_NAME)"
	@echo "  make test             Run unit, specification, and property tests (-count=1)"
	@echo "  make test-race        Run tests with Go race detector"
	@echo "  make test-adversarial Run reusable adversarial harnesses in agent_work/scripts/adversarial"
	@echo "  make vet              Run go vet across all packages"
	@echo "  make fuzz             Run short smoke pass on all fuzz targets (FUZZTIME=$(FUZZTIME))"
	@echo "  make cross-build      Verify CGO_ENABLED=0 builds for linux/amd64 and darwin/arm64"
	@echo "  make check            Run vet, test, test-race, test-adversarial, cross-build, and git diff --check"
	@echo "  make quickstart       Build and run examples/quickstart.sh in a scratch directory"
	@echo "  make clean            Remove local build artifacts ($(BUILD_DIR))"

build:
	@mkdir -p "$(BUILD_DIR)"
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o "$(BUILD_DIR)/$(BIN_NAME)" ./cmd/labexp

install:
	@mkdir -p "$(INSTALL_DIR)"
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o "$(INSTALL_DIR)/$(BIN_NAME)" ./cmd/labexp
	@echo "Installed $(INSTALL_DIR)/$(BIN_NAME)"

test:
	go test -count=1 ./...

test-race:
	go test -race ./...

test-adversarial:
	go test -tags=adversarial -race -count=1 -v ./agent_work/scripts/adversarial/...

vet:
	go vet ./...

fuzz:
	go test -run='^$$' -fuzz='^FuzzParseSlug$$' -fuzztime="$(FUZZTIME)" ./internal/domain
	go test -run='^$$' -fuzz='^FuzzParseManifest$$' -fuzztime="$(FUZZTIME)" ./internal/config
	go test -run='^$$' -fuzz='^FuzzGoTestJSONParser$$' -fuzztime="$(FUZZTIME)" ./internal/parser
	go test -run='^$$' -fuzz='^FuzzGoFuzzParser$$' -fuzztime="$(FUZZTIME)" ./internal/parser
	go test -run='^$$' -fuzz='^FuzzCustomJSONParser$$' -fuzztime="$(FUZZTIME)" ./internal/parser

cross-build:
	@tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT; \
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o "$$tmp/$(BIN_NAME)-linux-amd64" ./cmd/labexp; \
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o "$$tmp/$(BIN_NAME)-darwin-arm64" ./cmd/labexp; \
	echo "Cross-builds OK: linux/amd64, darwin/arm64"

check: vet test test-race test-adversarial cross-build
	git -C .. diff --check

quickstart: build
	LABEXP="$(BUILD_DIR)/$(BIN_NAME)" bash examples/quickstart.sh

clean:
	rm -rf "$(BUILD_DIR)"
