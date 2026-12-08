# Go MCP Metrics Explorer

A Twelve-Factor Go MCP server (`github.com/modelcontextprotocol/go-sdk`) with OAuth 2.1 / OIDC JWT authentication (Keycloak), role-based metric access control (RBAC), SQLite persistence (`modernc.org/sqlite`), and an embedded single-file MCP App UI (`@modelcontextprotocol/ext-apps`).

## Architecture & Boundaries

- **`internal/metrics`**: Pure Go standard-library domain models, view DTOs (`CatalogView`, `DescriptionView`, `SeriesView`), RBAC evaluation (`HasAccess`), filter clamping, and `Store` interface. Zero database, HTTP, JWT, or MCP SDK imports.
- **`internal/store`**: Pure-Go SQLite persistence (`WAL`, `busy_timeout`), schema migrations (`daily_usage`), deterministic 30-day multi-service seeding (`api-gateway`, `embeddings`, `llm-inference`), and whitelisted SQL aggregations.
- **`internal/auth`**: OAuth 2.1 JWKS JWT verifier (`RS256`/`ES256`, `iss`, `aud`, `exp`, `mcp:tools` scope), RFC 9728 protected-resource metadata handlers, and dev-mode auth middleware (`X-Debug-User` / `X-Debug-Roles`).
- **`internal/config`**: Twelve-Factor `METRICS_*` environment configuration with 1:1 stdlib `flag` overrides and a production guard rejecting `auth-mode=dev` when `METRICS_ENV=production`.
- **`internal/mcpserver`**: Stateless JSON Streamable HTTP MCP server (`Stateless: true`, `JSONResponse: true`), embedded `ui://metrics/app.html` resource (`text/html;profile=mcp-app`), 4 RBAC-enforced tools (`list_metrics`, `describe_metric`, `get_metric`, `open_metrics_explorer`), and the dev-only browser preview host (`/preview`).
- **`ui/`**: TypeScript + Vite single-file MCP App (`vite-plugin-singlefile`) compiling into `internal/mcpserver/ui/index.html`.
- **`cmd/server`**: Single-binary CLI entrypoint with `serve`, `migrate`, `seed`, `catalog`, `healthcheck`, and `version` subcommands.

## Metrics Catalog & RBAC Personas

| Key | Name | Unit | Required Role |
| :--- | :--- | :--- | :--- |
| `requests` | Total API Requests | `count` | *(any authenticated user)* |
| `tokens` | LLM Token Volume | `tokens` | *(any authenticated user)* |
| `cost_usd` | Estimated Spend | `USD` | `finance` |
| `p95_latency_ms` | P95 Request Latency | `ms` | `sre` |

Pre-seeded personas (available in `dev` mode, `catalog --as-user`, and Keycloak realm `mcp` with password `password`):

- **`alice`** (`analyst`): accesses `requests`, `tokens`; denied on `cost_usd`, `p95_latency_ms`.
- **`bob`** (`analyst`, `finance`): accesses `requests`, `tokens`, `cost_usd`; denied on `p95_latency_ms`.
- **`charlie`** (`analyst`, `finance`, `sre`): accesses all 4 metrics.
- **`admin`** (`admin`): full access override across all metrics.

## Twelve-Factor CLI Subcommands & Environment Variables

```bash
metrics-server serve       # Run HTTP/MCP server (default subcommand)
metrics-server migrate     # Apply SQLite schema migrations and exit
metrics-server seed        # Migrate + seed deterministic trailing usage data
metrics-server catalog     # Print metric catalog & RBAC matrix (--as-user, --roles, --json)
metrics-server healthcheck # Probe /healthz for container HEALTHCHECK
metrics-server version     # Print binary and Go runtime version
```

Key `METRICS_*` environment variables (all overridable 1:1 via CLI flags):

| Variable | Flag | Default | Description |
| :--- | :--- | :--- | :--- |
| `METRICS_ENV` | `--env` | `development` | `development` or `production` |
| `METRICS_HTTP_ADDR` | `--http-addr` | `:8080` | HTTP listen address |
| `METRICS_SHUTDOWN_TIMEOUT` | `--shutdown-timeout` | `10s` | Graceful HTTP drain timeout |
| `METRICS_LOG_LEVEL` | `--log-level` | `info` | `debug`, `info`, `warn`, or `error` |
| `METRICS_LOG_FORMAT` | `--log-format` | `text` | `text` or `json` (written to stdout) |
| `METRICS_DB_DSN` | `--db-dsn` | `file:metrics.db` | SQLite DSN |
| `METRICS_AUTO_MIGRATE` | `--auto-migrate` | `true` | Apply migrations on `serve` |
| `METRICS_AUTO_SEED` | `--auto-seed` | `true` | Seed 30 days on `serve` |
| `METRICS_AUTH_MODE` | `--auth-mode` | `oauth` | `oauth` or `dev` (forbidden in `production`) |
| `METRICS_DEV_USER` | `--dev-user` | `alice` | Default persona in `dev` mode |
| `METRICS_DEV_ROLES` | `--dev-roles` | `""` | Optional CSV role override in `dev` mode |
| `METRICS_RESOURCE_URL` | `--resource-url` | `http://localhost:8080/mcp` | Expected JWT `aud` & RFC 9728 `resource` |
| `METRICS_PUBLIC_BASE_URL` | `--public-base-url` | `http://localhost:8080` | Base URL for `WWW-Authenticate` metadata link |
| `METRICS_OAUTH_ISSUER_URL` | `--oauth-issuer-url` | `http://localhost:8081/realms/mcp` | Expected JWT `iss` & authorization server |
| `METRICS_OAUTH_JWKS_URL` | `--oauth-jwks-url` | `http://localhost:8081/realms/mcp/protocol/openid-connect/certs` | OIDC JWKS endpoint |
| `METRICS_OAUTH_REQUIRED_SCOPE` | `--oauth-required-scope` | `mcp:tools` | Required scope for `/mcp` |
| `METRICS_UI_FILE` | `--ui-file` | `""` | Disk HTML override for live UI development |

## Local Dev & Interactive Browser UI Preview

Start the server in `dev` mode with live UI reload:

```bash
make dev
```

Open **`http://localhost:8080/preview`** in your browser. The dev preview host renders the sandboxed MCP App iframe (`sandbox="allow-scripts"`) over the `@modelcontextprotocol/ext-apps` `postMessage` bridge (`2026-01-26`) and provides:

- **Persona switcher** (`alice`, `bob`, `charlie`, `admin`) sending `X-Debug-User` on `/mcp` requests
- **Boot actions** (`Launch Catalog`, `Launch Spend (RBAC test)`) to test RBAC error banners live
- **Light / Dark theme toggle** pushing `ui/notifications/host-context-changed`

Optionally run `cd ui && npm run dev` (`vite build --watch`) in another terminal and refresh `/preview` to see UI edits immediately.

## Keycloak OAuth 2.1 Docker Compose Stack

Launch Keycloak 26 (`http://localhost:8081`, realm `mcp` auto-imported from `deploy/keycloak/realm-export.json`) and the distroless `mcp-server` container (`http://localhost:8080`):

```bash
make up
```

Verify RFC 9728 discovery and obtain an access token for `bob` via the pre-configured `mcp-cli` client:

```bash
curl -fsS http://localhost:8080/.well-known/oauth-protected-resource/mcp

TOKEN=$(curl -fsS -X POST http://localhost:8081/realms/mcp/protocol/openid-connect/token \
  -d 'client_id=mcp-cli' \
  -d 'grant_type=password' \
  -d 'username=bob' \
  -d 'password=password' \
  -d 'scope=openid mcp:tools' | python3 -c 'import sys,json; print(json.load(sys.stdin)["access_token"])')

curl -fsS -X POST http://localhost:8080/mcp \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_metric","arguments":{"metric":"cost_usd"}}}'
```

Stop the stack with `make down`.

## Quality, Linting & Smoke Verification

```bash
make build   # Build Vite single-file UI and ./bin/metrics-server
make check   # Run go vet, golangci-lint run/fmt, and go test -race -cover ./...
make smoke   # Run end-to-end HTTP, MCP tool, and RBAC smoke checks against a temp DB
```
