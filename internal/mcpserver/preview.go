package mcpserver

import (
	"net/http"
)

// RegisterPreviewRoutes mounts the development-only MCP App preview host and HTML asset endpoints.
func RegisterPreviewRoutes(mux *http.ServeMux, opts Options) {
	mux.HandleFunc("GET /preview/app.html", func(w http.ResponseWriter, _ *http.Request) {
		html, err := loadAppHTML(opts.UIFile)
		if err != nil {
			http.Error(w, "failed to load MCP App HTML: "+err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(html))
	})

	mux.HandleFunc("GET /preview", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(previewHostHTML))
	})
}

const previewHostHTML = `<!doctype html>
<html lang="en" data-theme="light">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>Metrics Explorer — Dev Preview Host</title>
  <style>
    :root {
      --host-bg: #f3f4f6;
      --host-surface: #ffffff;
      --host-border: #e5e7eb;
      --host-text: #111827;
      --host-muted: #6b7280;
      --host-accent: #2563eb;
      --host-accent-text: #ffffff;
      --host-btn-bg: #f9fafb;
      --host-btn-hover: #f3f4f6;
    }
    html[data-theme="dark"] {
      --host-bg: #0f172a;
      --host-surface: #1e293b;
      --host-border: #334155;
      --host-text: #f8fafc;
      --host-muted: #94a3b8;
      --host-accent: #3b82f6;
      --host-accent-text: #ffffff;
      --host-btn-bg: #0f172a;
      --host-btn-hover: #334155;
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
      background: var(--host-bg);
      color: var(--host-text);
      line-height: 1.4;
    }
    .toolbar {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      padding: 10px 16px;
      background: var(--host-surface);
      border-bottom: 1px solid var(--host-border);
    }
    .toolbar-brand {
      display: flex;
      align-items: center;
      gap: 8px;
      font-size: 14px;
      font-weight: 600;
    }
    .badge {
      font-size: 11px;
      font-weight: 600;
      padding: 2px 7px;
      border-radius: 999px;
      background: rgba(245, 158, 11, 0.16);
      color: #b45309;
      border: 1px solid rgba(245, 158, 11, 0.35);
    }
    html[data-theme="dark"] .badge {
      color: #fbbf24;
    }
    .toolbar-controls {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      gap: 10px;
    }
    label.control {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      font-size: 12px;
      color: var(--host-muted);
      font-weight: 500;
    }
    select, button {
      font: inherit;
      font-size: 12px;
      color: var(--host-text);
      background: var(--host-btn-bg);
      border: 1px solid var(--host-border);
      border-radius: 6px;
      padding: 5px 10px;
      cursor: pointer;
    }
    button:hover, select:hover {
      background: var(--host-btn-hover);
    }
    button.active {
      background: var(--host-accent);
      border-color: var(--host-accent);
      color: var(--host-accent-text);
    }
    .stage {
      max-width: 1040px;
      margin: 16px auto;
      padding: 0 16px;
    }
    iframe#mcp-app-frame {
      width: 100%;
      height: 540px;
      border: 1px solid var(--host-border);
      border-radius: 10px;
      background: var(--host-surface);
      display: block;
    }
  </style>
</head>
<body>
  <header class="toolbar">
    <div class="toolbar-brand">
      <span>Metrics Explorer Host</span>
      <span class="badge">DEV PREVIEW</span>
    </div>
    <div class="toolbar-controls">
      <label class="control">
        Persona
        <select id="persona-select">
          <option value="alice">alice (analyst)</option>
          <option value="bob">bob (analyst, finance)</option>
          <option value="charlie">charlie (analyst, finance, sre)</option>
          <option value="admin">admin (admin)</option>
        </select>
      </label>
      <button type="button" id="btn-launch-catalog">Launch Catalog</button>
      <button type="button" id="btn-launch-spend">Launch Spend (RBAC test)</button>
      <button type="button" id="btn-theme-light" class="active">Light</button>
      <button type="button" id="btn-theme-dark">Dark</button>
    </div>
  </header>
  <main class="stage">
    <iframe id="mcp-app-frame" sandbox="allow-scripts" src="/preview/app.html" title="Metrics Explorer MCP App"></iframe>
  </main>
  <script>
    (function () {
      const iframe = document.getElementById("mcp-app-frame");
      const personaSelect = document.getElementById("persona-select");
      const launchCatalogBtn = document.getElementById("btn-launch-catalog");
      const launchSpendBtn = document.getElementById("btn-launch-spend");
      const lightBtn = document.getElementById("btn-theme-light");
      const darkBtn = document.getElementById("btn-theme-dark");

      let currentPersona = personaSelect.value;
      let currentTheme = "light";
      let nextHostRPCId = 1;
      let lastBootArgs = {};

      function postToApp(payload) {
        if (iframe.contentWindow) {
          iframe.contentWindow.postMessage(payload, "*");
        }
      }

      async function callBackendTool(name, args, rpcId) {
        const id = rpcId !== undefined ? rpcId : ("host-" + nextHostRPCId++);
        const resp = await fetch("/mcp", {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "Accept": "application/json, text/event-stream",
            "X-Debug-User": currentPersona
          },
          body: JSON.stringify({
            jsonrpc: "2.0",
            id: id,
            method: "tools/call",
            params: {
              name: name,
              arguments: args || {}
            }
          })
        });

        const text = await resp.text();
        let rpc;
        try {
          rpc = JSON.parse(text);
        } catch (err) {
          if (!resp.ok) {
            throw new Error("HTTP " + resp.status + ": " + text);
          }
          throw err;
        }
        if (!resp.ok && !rpc.error) {
          throw new Error("HTTP " + resp.status + ": " + text);
        }
        return rpc;
      }

      async function launchExplorer(args) {
        lastBootArgs = args || {};
        postToApp({
          jsonrpc: "2.0",
          method: "ui/notifications/tool-input",
          params: { arguments: lastBootArgs }
        });
        try {
          const rpc = await callBackendTool("open_metrics_explorer", lastBootArgs);
          if (rpc.error) {
            postToApp({
              jsonrpc: "2.0",
              method: "ui/notifications/tool-result",
              params: {
                isError: true,
                content: [{ type: "text", text: rpc.error.message || "Tool call failed" }]
              }
            });
            return;
          }
          postToApp({
            jsonrpc: "2.0",
            method: "ui/notifications/tool-result",
            params: rpc.result
          });
        } catch (err) {
          postToApp({
            jsonrpc: "2.0",
            method: "ui/notifications/tool-result",
            params: {
              isError: true,
              content: [{ type: "text", text: err && err.message ? err.message : String(err) }]
            }
          });
        }
      }

      function setTheme(theme) {
        currentTheme = theme === "dark" ? "dark" : "light";
        document.documentElement.setAttribute("data-theme", currentTheme);
        lightBtn.classList.toggle("active", currentTheme === "light");
        darkBtn.classList.toggle("active", currentTheme === "dark");
        postToApp({
          jsonrpc: "2.0",
          method: "ui/notifications/host-context-changed",
          params: { theme: currentTheme }
        });
      }

      window.addEventListener("message", async function (event) {
        if (event.source !== iframe.contentWindow) {
          return;
        }
        const msg = event.data;
        if (!msg || msg.jsonrpc !== "2.0") {
          return;
        }

        if (msg.method === "ui/initialize") {
          postToApp({
            jsonrpc: "2.0",
            id: msg.id,
            result: {
              protocolVersion: "2026-01-26",
              hostInfo: {
                name: "Metrics Explorer Dev Preview",
                version: "1.0.0"
              },
              hostCapabilities: {
                serverTools: {}
              },
              hostContext: {
                theme: currentTheme,
                displayMode: "inline",
                platform: "web"
              }
            }
          });
          return;
        }

        if (msg.method === "ui/notifications/initialized") {
          await launchExplorer({});
          return;
        }

        if (msg.method === "tools/call") {
          const params = msg.params || {};
          try {
            const rpc = await callBackendTool(params.name, params.arguments || {}, msg.id);
            if (rpc.error) {
              postToApp({ jsonrpc: "2.0", id: msg.id, error: rpc.error });
            } else {
              postToApp({ jsonrpc: "2.0", id: msg.id, result: rpc.result });
            }
          } catch (err) {
            postToApp({
              jsonrpc: "2.0",
              id: msg.id,
              error: {
                code: -32603,
                message: err && err.message ? err.message : String(err)
              }
            });
          }
          return;
        }

        if (msg.method === "ui/notifications/size-changed") {
          if (msg.params && typeof msg.params.height === "number") {
            iframe.style.height = Math.max(420, Math.ceil(msg.params.height) + 8) + "px";
          }
          return;
        }

        if (msg.method === "ping") {
          postToApp({ jsonrpc: "2.0", id: msg.id, result: {} });
        }
      });

      personaSelect.addEventListener("change", function () {
        currentPersona = personaSelect.value;
        void launchExplorer(lastBootArgs);
      });

      launchCatalogBtn.addEventListener("click", function () {
        void launchExplorer({});
      });

      launchSpendBtn.addEventListener("click", function () {
        void launchExplorer({ metric: "cost_usd" });
      });

      lightBtn.addEventListener("click", function () {
        setTheme("light");
      });

      darkBtn.addEventListener("click", function () {
        setTheme("dark");
      });
    })();
  </script>
</body>
</html>
`
