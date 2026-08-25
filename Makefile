SHELL := /bin/bash

TOOLS_DIR := $(CURDIR)/.tools
BIN_DIR := $(TOOLS_DIR)/bin
GO_VERSION := 1.26.6
GO_ARCHIVE := go$(GO_VERSION).linux-amd64.tar.gz
GO_SHA256 := 708effb774be8237570d0add163225abbdfaf4fca28b2611df167beba4feef89
GO_ROOT := $(TOOLS_DIR)/go
GO := $(GO_ROOT)/bin/go
CLIENT_BIN := $(BIN_DIR)/codex-remote-client
WEB_DIR := $(CURDIR)/web
NPM := npm

.PHONY: tools protocol-check protocol-generate generate test check build clean-tools web-install web-test web-wasm web-build web-dev web-derp-port-check web-check integration-smoke integration-full

tools: $(GO)

$(GO):
	@mkdir -p $(TOOLS_DIR)
	curl -fL --retry 3 -o $(TOOLS_DIR)/$(GO_ARCHIVE) https://dl.google.com/go/$(GO_ARCHIVE)
	@printf '%s  %s\n' '$(GO_SHA256)' '$(TOOLS_DIR)/$(GO_ARCHIVE)' | sha256sum --check
	tar -C $(TOOLS_DIR) -xzf $(TOOLS_DIR)/$(GO_ARCHIVE)
	rm $(TOOLS_DIR)/$(GO_ARCHIVE)

protocol-check: $(GO)
	$(GO) run ./cmd/protocolsync -check

protocol-generate: $(GO)
	$(GO) run ./cmd/protocolsync -write

generate: protocol-generate

test: $(GO)
	$(GO) test ./...
	GO_BIN=$(GO) ./scripts/tailscale-native-direct.sh test ./...

build: $(GO)
	@mkdir -p $(BIN_DIR)
	GO_BIN=$(GO) ./scripts/tailscale-native-direct.sh build $(CLIENT_BIN) ./cmd/codex-remote-client

web-install:
	cd $(WEB_DIR) && $(NPM) ci

web-test: web-install
	cd $(WEB_DIR) && $(NPM) test

web-wasm: $(GO)
	GO_BIN=$(GO) ./scripts/build-web-wasm.sh

web-build: web-install web-wasm
	cd $(WEB_DIR) && $(NPM) run build

web-dev: web-install web-wasm
	@echo 'Codex Remote Web will listen on all interfaces (HTTP, port 4173).'
	@echo '  Local:     http://127.0.0.1:4173'
	@echo '  LAN:       http://<this-machine-LAN-IP>:4173'
	@echo '  Tailscale: http://<this-machine-Tailscale-IP>:4173'
	@for ip in $$(hostname -I 2>/dev/null); do echo "  Detected:  http://$$ip:4173"; done
	cd $(WEB_DIR) && $(NPM) run dev

web-derp-port-check: $(GO)
	GO_BIN=$(GO) ./scripts/check-tailscale-derp-port.sh

# This is deterministic local coverage only. It deliberately does not attempt
# a real interactive Tailnet login or require a reachable Host.
web-check: web-test web-build web-derp-port-check

# Explicit real-Host checks. They are intentionally outside check/test and do
# not start or modify the Host process.
integration-smoke:
	./scripts/integration-real-host.sh smoke

integration-full:
	./scripts/integration-real-host.sh full

check: protocol-check test

clean-tools:
	rm -rf $(TOOLS_DIR)
