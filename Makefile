SHELL := /bin/bash

TOOLS_DIR := $(CURDIR)/.tools
BIN_DIR := $(TOOLS_DIR)/bin
GO_VERSION := 1.26.5
GO_ARCHIVE := go$(GO_VERSION).linux-amd64.tar.gz
GO_SHA256 := 5c2c3b16caefa1d968a94c1daca04a7ca301a496d9b086e17ad77bb81393f053
GO_ROOT := $(TOOLS_DIR)/go
GO := $(GO_ROOT)/bin/go
BUF_VERSION := 1.47.2
BUF_SHA256 := 3a0c4da8d46eea8136affa63db202c76a44f8112384160b73c3fffb1cf14b5d8
BUF := $(BIN_DIR)/buf
PROTOC_GEN_GO_VERSION := 1.36.11
PROTOC_GEN_GO := $(BIN_DIR)/protoc-gen-go
CLIENT_BIN := $(BIN_DIR)/codex-remote-client
WEB_DIR := $(CURDIR)/web
NPM := npm

.PHONY: tools proto-lint proto-compile proto-generate generate test check build clean-tools web-install web-test web-wasm web-build web-dev web-check

tools: $(GO) $(BUF) $(PROTOC_GEN_GO)

$(GO):
	@mkdir -p $(TOOLS_DIR)
	curl -fL --retry 3 -o $(TOOLS_DIR)/$(GO_ARCHIVE) https://dl.google.com/go/$(GO_ARCHIVE)
	@printf '%s  %s\n' '$(GO_SHA256)' '$(TOOLS_DIR)/$(GO_ARCHIVE)' | sha256sum --check
	tar -C $(TOOLS_DIR) -xzf $(TOOLS_DIR)/$(GO_ARCHIVE)
	rm $(TOOLS_DIR)/$(GO_ARCHIVE)

$(BUF):
	@mkdir -p $(BIN_DIR)
	curl -fL --retry 3 -o $(BUF) https://github.com/bufbuild/buf/releases/download/v$(BUF_VERSION)/buf-Linux-x86_64
	@printf '%s  %s\n' '$(BUF_SHA256)' '$(BUF)' | sha256sum --check
	chmod +x $(BUF)

$(PROTOC_GEN_GO): $(GO) Makefile
	@mkdir -p $(BIN_DIR)
	GOBIN=$(BIN_DIR) $(GO) install google.golang.org/protobuf/cmd/protoc-gen-go@v$(PROTOC_GEN_GO_VERSION)

proto-lint: $(BUF)
	cd protocol && $(BUF) lint

proto-compile: $(BUF)
	cd protocol && $(BUF) build

proto-generate: $(BUF) $(PROTOC_GEN_GO)
	cd protocol && $(BUF) generate

generate: proto-generate

test: $(GO)
	$(GO) test ./...

build: $(GO)
	@mkdir -p $(BIN_DIR)
	$(GO) build -o $(CLIENT_BIN) ./cmd/codex-remote-client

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

# This is deterministic local coverage only. It deliberately does not attempt
# a real interactive Tailnet login or require a reachable Host.
web-check: web-test web-build

check: proto-lint proto-compile proto-generate test

clean-tools:
	rm -rf $(TOOLS_DIR)
