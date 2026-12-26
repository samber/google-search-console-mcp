package tools

import (
	"encoding/base64"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// iconMIMEType is the media type of the embedded icon.
	iconMIMEType = "image/svg+xml"
	// iconSizeAny is the MCP size hint for scalable formats such as SVG.
	iconSizeAny = "any"
	// iconSVG is the same icon as site/public/favicon.svg. Keep
	// both in sync. It is inlined as a data URI so clients show it without
	// fetching a URL, which works for self-hosted instances too.
	iconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="7" fill="#0d253f"/><path d="M21 21l6 6" stroke="#2fd18b" stroke-width="3.6" stroke-linecap="round"/><circle cx="14" cy="14" r="9.6" fill="#ffffff"/><rect x="8.6" y="14.2" width="2.8" height="4.4" rx="0.8" fill="#2340c7"/><rect x="12.6" y="11.4" width="2.8" height="7.2" rx="0.8" fill="#2340c7"/><rect x="16.6" y="8.4" width="2.8" height="10.2" rx="0.8" fill="#ff4f81"/></svg>`
)

// serverIcons returns the icons advertised in the server's implementation info.
func serverIcons() []mcp.Icon {
	return []mcp.Icon{{
		Source:   "data:" + iconMIMEType + ";base64," + base64.StdEncoding.EncodeToString([]byte(iconSVG)),
		MIMEType: iconMIMEType,
		Sizes:    []string{iconSizeAny},
	}}
}
