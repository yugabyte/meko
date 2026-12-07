# Voyager Migration Factory (me_voyager, run as meko voyager): a Meko extension. `make` builds the UI and the binary.
# Needs Go (the version in go.mod) and Node 22 or newer. The demo keeps a Node in .tools
# (demo/setup/up.sh downloads it); when it is there it goes first on PATH.
NODE_BIN ?= $(abspath .tools/node-v22.18.0-linux-x64/bin)
export PATH := $(NODE_BIN):$(PATH)

.PHONY: all web build test install
all: web build

web/node_modules: web/package.json web/package-lock.json
	cd web && npm ci --no-audit --no-fund && touch node_modules

# The UI, built into cmd/voyager/web/dist, which the binary embeds. Without it the binary still
# builds and serves a placeholder page.
web: web/node_modules
	cd web && npm run build

# bin/me_voyager. Put this bin/ on PATH (demo/env.sh does), where `meko extension install
# voyager-migration-factory` finds it; people then run it as meko voyager <command>.
build:
	go build -ldflags "-X main.Version=0.1.0-dev" -o bin/me_voyager ./cmd/voyager

test:
	go vet ./... && go test ./...

# What the demo's setup runs. Nothing is linked into ~/.local/bin, which every Meko on the host shares.
install: all
