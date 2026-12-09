# Go MCP Metrics Explorer

A production-structured, Twelve-Factor Go MCP server (`github.com/modelcontextprotocol/go-sdk`) featuring OAuth 2.1 / OIDC JWT authentication with Keycloak, server-side role-based metric access control (RBAC), pure-Go SQLite persistence (`modernc.org/sqlite`), and an embedded single-file SEP-1865 MCP App UI (`@modelcontextprotocol/ext-apps`).

## Feature Highlights

- **Pure-Go `CGO_ENABLED=0` Static Binary:** Zero Cgo dependencies; `modernc.org/sqlite` compiles cleanly into a distroless container (`gcr.io/distroless/static-debian12:nonroot`).
- **OAuth 2.1 + RFC 9728 / RFC 8707 Audience Binding:** Validates `RS256`/`ES256` JWTs via OIDC JWKS, enforces issuer (`iss`), resource audience (`aud`), expiry (`exp`), and required scope (`mcp:tools`), and serves unauthenticated `/.well-known/oauth-protected-resource` discovery metadata.
- **Server-Side RBAC:** Enforces role requirements (`finance`, `sre`, `admin`) inside the domain service before any query executes, returning structured tool errors on unauthorized access.
- **Unified SQLite Aggregation:** Computes both daily time-series points and window-level rollup summaries (`SeriesSummary`) in SQLite using a whitelisted metric expression map—zero dynamic SQL concatenation and zero duplicate rollup logic.
- **Embedded SEP-1865 MCP App UI:** Compiles a TypeScript + Vite single-file HTML bundle (`internal/mcpserver/ui/index.html`) served via `ui://metrics/app.html` (`text/html;profile=mcp-app`) alongside a local `/preview` dev harness.
- **Twelve-Factor CLI:** Single binary exposing `serve`, `migrate`, `seed`, `catalog`, `healthcheck`, and `version` subcommands with `METRICS_*` environment variables and 1:1 `flag` overrides.

## Architecture

```mermaid
flowchart LR
    Client["MCP Client / AI Host"] -->|"/mcp (Bearer JWT or Dev Auth)"| Auth["internal/auth (OIDC JWKS + RFC 9728)"]
    Client -->|"/.well-known/oauth-protected-resource"| Auth
    Browser["Dev Browser (/preview)"] -->|"postMessage (2026-01-26)"| Preview["Preview Host + Sandboxed Iframe"]
    Preview -->|"JSON-RPC /mcp"| Auth
    Auth -->|"Caller{Sub, Username, Roles}"| MCP["internal/mcpserver (Tools + ui://metrics/app.html)"]
    MCP -->|"Service.List / Describe / GetMetric"| Domain["internal/metrics (Catalog, RBAC, Filter Bounds)"]
    Domain -->|"Store interface"| Store["internal/store (modernc.org/sqlite + WAL)"]
    Keycloak["Keycloak 26 (Realm: mcp)"] -.->|"OIDC JWKS + Tokens (mcp:tools)"| Auth
    Keycloak -.->|"OAuth 2.1 Auth Code + PKCE / DCR"| Client
```

### Package Boundaries

- **`internal/metrics`**: Pure Go standard-library domain models, view DTOs (`CatalogView`, `DescriptionView`, `SeriesView`, `SeriesSummary`), RBAC checks (`HasAccess`), filter normalization/clamping, and the `Store` interface.
- **`internal/store`**: Pure-Go SQLite persistence (`WAL`, `busy_timeout=5000`), schema migrations (`daily_usage`), deterministic 30-day multi-service seeding (`api-gateway`, `embeddings`, `llm-inference`), health `Ping`, and whitelisted SQL aggregations.
- **`internal/auth`**: OAuth 2.1 JWKS JWT verifier (`RS256`/`ES256`, `iss`, `aud`, `exp`, `mcp:tools` scope), RFC 9728 protected-resource metadata handlers, caller extraction (`CallerFromRequest`), and dev-mode auth middleware (`X-Debug-User` / `X-Debug-Roles`).
- **`internal/config`**: Twelve-Factor `METRICS_*` environment configuration with 1:1 stdlib `flag` overrides and a production guard rejecting `auth-mode=dev` when `METRICS_ENV=production`.
- **`internal/mcpserver`**: Stateless JSON Streamable HTTP MCP server (`Stateless: true`, `JSONResponse: true`), embedded `ui://metrics/app.html` resource, four RBAC-enforced tools (`list_metrics`, `describe_metric`, `get_metric`, `open_metrics_explorer`), and the dev-only browser preview host (`/preview`).
- **`ui/`**: TypeScript + Vite single-file MCP App (`vite-plugin-singlefile`) compiling into `internal/mcpserver/ui/index.html`.
- **`cmd/server`**: Single-binary CLI entrypoint with `serve`, `migrate`, `seed`, `catalog`, `healthcheck`, and `version` subcommands.

## Key Architectural Decisions

1. **Strict Dependency Inversion (`internal/metrics` ← `internal/store`)**
   `internal/metrics` depends strictly on the Go standard library—zero SQL, HTTP, JWT, or MCP SDK imports. Persistence is abstracted behind `metrics.Store`, and `internal/store` maps whitelisted metric keys to fixed SQL aggregation expressions (`metricSQLSpec`) rather than interpolating user input into queries.
2. **Unified SQLite Computation (`SeriesSummary`)**
   Both daily time-series points and window summary statistics (`Days`, `Total`, `DailyAvg`, `LatestDate`, `LatestValue`, `PeakDate`, `PeakService`, `PeakValue`) are computed in one CTE-backed SQLite query inside `internal/store`. Additive metrics (`requests`, `tokens`, `cost_usd`) compute window `Total` directly over raw rows (for example `ROUND(SUM(cost_usd), 2)`) to avoid double-rounding drift from summing pre-rounded daily values, while non-additive metrics (`p95_latency_ms`) use `MAX(p95_latency_ms)` and omit `Total` (`nil`). Neither `internal/mcpserver` nor the TypeScript UI performs rollup math.
3. **Headless Tools + On-Demand UI Launcher (`open_metrics_explorer`)**
   `list_metrics`, `describe_metric`, and `get_metric` declare `_meta.ui.visibility: ["model", "app"]`, allowing the LLM to answer direct metric questions cleanly in plain chat text without spawning an iframe. `open_metrics_explorer` declares `_meta.ui.resourceUri: "ui://metrics/app.html"` and launches the interactive multi-view SVG chart/catalog app only on demand; once mounted, the UI invokes `list_metrics`, `describe_metric`, and `get_metric` directly via JSON-RPC `postMessage` (`app.callServerTool`) with zero extra LLM round-trips.

## Metrics Catalog & Demo RBAC Personas

| Key | Name | Unit | Aggregation | Required Role |
| :--- | :--- | :--- | :--- | :--- |
| `requests` | Total API Requests | `count` | `SUM` (additive) | *(any authenticated user)* |
| `tokens` | LLM Token Volume | `tokens` | `SUM` (additive) | *(any authenticated user)* |
| `cost_usd` | Estimated Spend | `USD` | `ROUND(SUM, 2)` (additive) | `finance` |
| `p95_latency_ms` | P95 Request Latency | `ms` | `MAX` (non-additive) | `sre` |

Pre-seeded personas (available in `dev` mode via `X-Debug-User`, `catalog --as-user`, and Keycloak realm `mcp` with password `password`):

| User | Roles | Accessible Metrics | Denied Metrics |
| :--- | :--- | :--- | :--- |
| `alice` | `analyst` | `requests`, `tokens` | `cost_usd`, `p95_latency_ms` |
| `bob` | `analyst`, `finance` | `requests`, `tokens`, `cost_usd` | `p95_latency_ms` |
| `charlie` | `analyst`, `finance`, `sre` | `requests`, `tokens`, `cost_usd`, `p95_latency_ms` | *(none)* |
| `admin` | `admin` | `requests`, `tokens`, `cost_usd`, `p95_latency_ms` | *(none)* |

## Quickstart 1: Local Dev & Browser UI Preview

Run the server in `dev` auth mode with live UI file loading:

```bash
make dev
```

Open **`http://localhost:8080/preview`** in your browser. The dev preview host mounts the sandboxed MCP App iframe (`sandbox="allow-scripts"`) over the `@modelcontextprotocol/ext-apps` `postMessage` bridge (`2026-01-26`) and provides:

- **Persona switcher** (`alice`, `bob`, `charlie`, `admin`) sending `X-Debug-User` on `/mcp` calls
- **Boot actions** (`Launch Catalog`, `Launch Spend (RBAC test)`) to exercise interactive navigation and RBAC denial banners live
- **Light / Dark theme toggle** pushing `ui/notifications/host-context-changed`

For live frontend editing, run Vite in watch mode in a second terminal and refresh `/preview` after edits:

```bash
cd ui && npm run dev
```

## Quickstart 2: Full Keycloak OAuth 2.1 Stack

Launch Keycloak 26 (`http://localhost:8081`, realm `mcp` auto-imported from `deploy/keycloak/realm-export.json`) and the distroless `mcp-server` container (`http://localhost:8080`):

```bash
make up
```

Verify RFC 9728 protected-resource metadata and call `/mcp` as `bob` (`analyst`, `finance`) using the pre-configured `mcp-cli` client:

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

Stop the Docker Compose stack with `make down`.

### Connecting an MCP Assistant

With `make up` running (OAuth 2.1 + Keycloak DCR enabled on realm `mcp`):

- **Antigravity:** Add the server to `~/.gemini/config/mcp_config.json`:

  ```json
  {
    "mcpServers": {
      "metrics-explorer": {
        "url": "http://localhost:8080/mcp"
      }
    }
  }
  ```

  Then open **Customizations → Installed → MCP Servers**, click **Authenticate** next to `metrics-explorer`, and sign in with any demo persona (for example `bob` / `password`).

- **VS Code (GitHub Copilot):** Add `.vscode/mcp.json` to your workspace:

  ```json
  {
    "servers": {
      "metrics-explorer": {
        "type": "http",
        "url": "http://localhost:8080/mcp"
      }
    }
  }
  ```

- **Claude Desktop:** Bridge the OAuth-protected Streamable HTTP endpoint via `mcp-remote` in `claude_desktop_config.json`:

  ```json
  {
    "mcpServers": {
      "metrics-explorer": {
        "command": "npx",
        "args": ["-y", "mcp-remote", "http://localhost:8080/mcp"]
      }
    }
  }
  ```

- **ChatGPT (Web / Desktop — Developer Mode):** Because ChatGPT connects from OpenAI's cloud rather than `localhost`, expose both the MCP server (`:8080`) and Keycloak (`:8081`) over public **HTTPS** URLs (via deployment or tunnels such as Cloudflare Tunnel, `ngrok`, or Tailscale Funnel):

  1. **Align Public HTTPS Origins & Audience Claim:** Given public HTTPS endpoints `https://<mcp-host>` (`→ :8080`) and `https://<auth-host>` (`→ :8081`):
     - Update `included.custom.audience` on the `mcp:tools` audience mapper in `deploy/keycloak/realm-export.json` (or in Keycloak Admin under **Client scopes → `mcp:tools` → Mappers → `mcp-audience`**) to `https://<mcp-host>/mcp`.
     - Configure the stack URLs so `iss`, `aud`, and RFC 9728 metadata match your public HTTPS origins:
       ```bash
       # keycloak
       KC_HOSTNAME=https://<auth-host>

       # mcp-server
       METRICS_PUBLIC_BASE_URL=https://<mcp-host>
       METRICS_RESOURCE_URL=https://<mcp-host>/mcp
       METRICS_OAUTH_ISSUER_URL=https://<auth-host>/realms/mcp
       # Inside Docker Compose, keep METRICS_OAUTH_JWKS_URL=http://keycloak:8080/realms/mcp/protocol/openid-connect/certs
       ```
  2. **Enable Developer Mode in ChatGPT:** Open **Settings → Connectors** (or **Advanced / Developer mode**) and toggle on **Developer mode** *(on Business/Enterprise workspaces, an admin must allow custom MCP connectors)*.
  3. **Add Custom MCP Server:** Click **Create / Add custom MCP server**:
     - **Name:** `Metrics Explorer`
     - **Connection URL:** `https://<mcp-host>/mcp`
     - **Authentication:** **OAuth** *(Keycloak's anonymous DCR automatically accepts ChatGPT's `https://chatgpt.com/connector_platform_oauth_redirect` callback without manual client credentials)*
  4. **Authorize & Test:** Save the connector, click **Sign in** to authenticate against Keycloak (`alice`, `bob`, or `charlie` / `password`), then open a **new chat** with `Metrics Explorer` enabled to ask metric questions or run `open_metrics_explorer` inline.

## Twelve-Factor CLI Subcommands & Environment Reference

```bash
metrics-server serve       # Run HTTP/MCP server (default subcommand)
metrics-server migrate     # Apply SQLite schema migrations and exit
metrics-server seed        # Migrate + seed deterministic trailing usage data
metrics-server catalog     # Print metric catalog & RBAC matrix (--as-user, --roles, --json)
metrics-server healthcheck # Probe /healthz for container HEALTHCHECK
metrics-server version     # Print binary and Go runtime version
```

All runtime settings use `METRICS_*` environment variables with 1:1 CLI flag overrides:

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

## Development, Linting & Smoke Tests

```bash
make build   # Build Vite single-file UI and ./bin/metrics-server
make check   # Run go vet, golangci-lint run/fmt, and go test -race -cover ./...
make smoke   # Run end-to-end HTTP, MCP tool, and RBAC smoke checks against a temp DB
```

## License

Licensed under the [MIT License](LICENSE).
