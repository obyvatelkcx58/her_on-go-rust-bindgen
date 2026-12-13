SHELL := /bin/bash

.DEFAULT_GOAL := help

GO ?= go
# gointerop is built with the toolchain of go.mod, also by a newer local go: it runs that toolchain
# to read the Go packages it binds, and its output must not depend on the machine.
TOOLCHAIN := $(shell sed -n 's/^toolchain //p' go.mod)
BIN ?= bin/gointerop
# make dist: the CLI for each GOOS/GOARCH, pure Go (it runs go and rustfmt, it links no C code).
DIST_PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64
DIST_DIR ?= bin/dist
dist-os = $(word 1,$(subst /, ,$(1)))
dist-arch = $(word 2,$(subst /, ,$(1)))
dist-bin = $(DIST_DIR)/gointerop-$(call dist-os,$(1))-$(call dist-arch,$(1))$(if $(filter windows,$(call dist-os,$(1))),.exe)
GO_FILES_DIRS := . bindgen templates/core/go
RUST_TEMPLATES := templates/core/build.rs templates/core/src/lib.rs templates/umbrella/build.rs

export GOWORK := off

.PHONY: help build install dist test fmt fmt-check

help: ## Show available targets
	@grep -hE '^[a-zA-Z0-9_-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "} {printf "  %-12s %s\n", $$1, $$2}'

build: ## Build the gointerop CLI into BIN (default: bin/gointerop)
	GOTOOLCHAIN=$(TOOLCHAIN) $(GO) build -trimpath -o '$(BIN)' ./cmd/gointerop

install: ## Install the gointerop CLI into the bin folder of go (go install)
	GOTOOLCHAIN=$(TOOLCHAIN) $(GO) install -trimpath ./cmd/gointerop

dist: ## Build the gointerop CLI for each OS and CPU of DIST_PLATFORMS into DIST_DIR (gointerop-<os>-<arch>)
	$(foreach p,$(DIST_PLATFORMS),GOTOOLCHAIN=$(TOOLCHAIN) CGO_ENABLED=0 GOOS=$(call dist-os,$(p)) GOARCH=$(call dist-arch,$(p)) \
		$(GO) build -trimpath -o '$(call dist-bin,$(p))' ./cmd/gointerop &&) true

# The fixtures of the generator (bindgen/testdata) generate bindings and vet their shims with the Go
# runtime of templates/core.
test: ## Vet and test the CLI, the generator and the Go runtime of the core
	$(GO) vet ./... && $(GO) test ./...

# The Rust templates follow rustfmt.toml: a workspace that formats with the same settings finds its
# generated core and umbrella crates formatted already.
fmt: ## Format the Go code and the Rust templates
	gofmt -l -w $(GO_FILES_DIRS)
	rustfmt +nightly --edition 2024 --config-path rustfmt.toml $(RUST_TEMPLATES)

fmt-check: ## Check the formatting of the Go code and the Rust templates
	@test -z "$$(gofmt -l $(GO_FILES_DIRS))" || { gofmt -l $(GO_FILES_DIRS); exit 1; }
	rustfmt +nightly --edition 2024 --config-path rustfmt.toml --check $(RUST_TEMPLATES)
