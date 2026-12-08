package mcpserver

import (
	"embed"
	"os"
)

const (
	// AppResourceURI is the MCP App resource URI for the interactive metrics explorer UI.
	AppResourceURI = "ui://metrics/app.html"
	// AppMIMEType is the MCP App HTML MIME type.
	AppMIMEType = "text/html;profile=mcp-app"
)

//go:embed ui/index.html
var embeddedUI embed.FS

func loadAppHTML(overridePath string) (string, error) {
	if overridePath != "" {
		b, err := os.ReadFile(overridePath)
		return string(b), err
	}
	b, err := embeddedUI.ReadFile("ui/index.html")
	return string(b), err
}
