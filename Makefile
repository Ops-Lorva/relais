# Toujours passer par scripts/go : deux compilations au plus sur la machine,
# fichiers temporaires hors de /tmp.
GO      := scripts/go
# Deux suites de tags : hub-X.Y.Z (image du hub), agent-X.Y.Z (binaires de
# l'agent). Chaque version se lit sur son propre tag, préfixe retiré.
HUB_VERSION   ?= $(shell git describe --tags --match 'hub-*' --dirty 2>/dev/null | sed 's/^hub-//' | grep . || echo dev)
AGENT_VERSION ?= $(shell git describe --tags --match 'agent-*' --dirty 2>/dev/null | sed 's/^agent-//' | grep . || echo dev)

LDFLAGS       := -X github.com/Ops-Lorva/relais/internal/app.Version=$(HUB_VERSION)
AGENT_LDFLAGS := -s -w -X github.com/Ops-Lorva/relais/internal/agent.Version=$(AGENT_VERSION)

.PHONY: test build image agent fmt

test:
	$(GO) vet ./... && $(GO) test ./...

build:
	CGO_ENABLED=0 $(GO) build -ldflags "$(LDFLAGS)" -o bin/relais-hub ./cmd/relais-hub

# Image du hub, étiquetée comme sur ghcr.io.
image:
	docker build --build-arg VERSION=$(HUB_VERSION) -t ghcr.io/ops-lorva/relais-hub:$(HUB_VERSION) .

# Agent du boîtier : binaires Linux statiques et leurs empreintes.
agent:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GO) build -trimpath -ldflags "$(AGENT_LDFLAGS)" -o bin/relais-agent-linux-arm64 ./cmd/relais-agent
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 $(GO) build -trimpath -ldflags "$(AGENT_LDFLAGS)" -o bin/relais-agent-linux-armv7 ./cmd/relais-agent
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath -ldflags "$(AGENT_LDFLAGS)" -o bin/relais-agent-linux-amd64 ./cmd/relais-agent
	cd bin && sha256sum relais-agent-linux-arm64 relais-agent-linux-armv7 relais-agent-linux-amd64 > SHA256SUMS

fmt:
	$(GO) fmt ./...
