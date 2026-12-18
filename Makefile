GO ?= $(if $(wildcard .tools/go/bin/go),.tools/go/bin/go,go)
GOFMT = $(dir $(shell command -v $(GO)))gofmt
.PHONY: build bootstrap test check bench smoke stress
build:
	CGO_ENABLED=1 $(GO) build -trimpath -ldflags="-s -w" -o bin/agent-bridge ./cmd/agent-bridge
bootstrap:
	./scripts/bootstrap-go.sh
test:
	$(GO) test ./...
check:
	test -z "$$($(GOFMT) -l cmd internal)"
	$(GO) vet ./...
	$(GO) test -race ./...
bench:
	$(GO) test -run '^$$' -bench . -benchmem ./internal/board
smoke: build
	python3 tests/smoke.py ./bin/agent-bridge
	python3 tests/callbacks.py ./bin/agent-bridge
	python3 -B tests/collaboration.py ./bin/agent-bridge
	python3 -B tests/workflow.py ./bin/agent-bridge
	python3 -B tests/profiles.py ./bin/agent-bridge
stress:
	BRIDGE_STRESS=1 $(GO) test -count=1 -v -run TestSustainedWrites ./internal/board
