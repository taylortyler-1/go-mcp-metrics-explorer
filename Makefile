GOLANGCI_LINT ?= $(shell command -v golangci-lint 2>/dev/null || echo "$$(go env GOPATH)/bin/golangci-lint")

.PHONY: ui build test lint check dev up down smoke

ui:
	cd ui && npm run build

build: ui
	go build -o ./bin/metrics-server ./cmd/server

test:
	go test -race -cover ./...

lint:
	go vet ./...
	$(GOLANGCI_LINT) run ./...
	$(GOLANGCI_LINT) fmt --diff

check: lint test

dev:
	@echo "Preview UI: http://localhost:8080/preview"
	METRICS_AUTH_MODE=dev METRICS_DEV_USER=alice METRICS_UI_FILE=internal/mcpserver/ui/index.html go run ./cmd/server serve

up:
	docker compose up --build -d

down:
	docker compose down

smoke: build
	@set -eu; \
	TMP_DIR="$$(mktemp -d)"; \
	DB_DSN="file:$$TMP_DIR/smoke.db"; \
	PORT=18080; \
	BASE="http://127.0.0.1:$$PORT"; \
	cleanup() { \
		if [ -n "$${SERVER_PID:-}" ]; then kill "$$SERVER_PID" 2>/dev/null || true; wait "$$SERVER_PID" 2>/dev/null || true; fi; \
		rm -rf "$$TMP_DIR"; \
	}; \
	trap cleanup EXIT; \
	METRICS_HTTP_ADDR="127.0.0.1:$$PORT" METRICS_DB_DSN="$$DB_DSN" METRICS_AUTH_MODE=dev METRICS_DEV_USER=alice ./bin/metrics-server serve >"$$TMP_DIR/server.log" 2>&1 & \
	SERVER_PID=$$!; \
	i=0; until curl -fsS "$$BASE/healthz" >/dev/null 2>&1; do \
		i=$$((i + 1)); \
		if [ "$$i" -ge 30 ]; then cat "$$TMP_DIR/server.log"; exit 1; fi; \
		sleep 0.1; \
	done; \
	curl -fsS "$$BASE/healthz" | grep -q '"status":"ok"'; \
	curl -fsS "$$BASE/readyz" | grep -q '"status":"ready"'; \
	curl -fsS "$$BASE/.well-known/oauth-protected-resource/mcp" | grep -q '"http://localhost:8080/mcp"'; \
	curl -fsS "$$BASE/preview" | grep -q 'mcp-app-frame'; \
	curl -fsS -X POST "$$BASE/mcp" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_metrics","arguments":{}}}' | grep -q '"view":"list"'; \
	curl -fsS -X POST "$$BASE/mcp" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_metric","arguments":{"metric":"requests","days":7,"group_by":"total"}}}' | grep -q '"service":"all"'; \
	curl -fsS -X POST "$$BASE/mcp" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_metric","arguments":{"metric":"requests","days":7,"group_by":"service"}}}' | grep -q '"llm-inference"'; \
	curl -fsS -X POST "$$BASE/mcp" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H 'X-Debug-User: alice' -d '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_metric","arguments":{"metric":"cost_usd"}}}' | grep -q '"isError":true'; \
	curl -fsS -X POST "$$BASE/mcp" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H 'X-Debug-User: bob' -d '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_metric","arguments":{"metric":"cost_usd"}}}' | grep -q '"key":"cost_usd"'; \
	echo "Smoke test passed!"
