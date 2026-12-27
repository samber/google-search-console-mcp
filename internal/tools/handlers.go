package tools

import "github.com/modelcontextprotocol/go-sdk/mcp"

// Every tool declares its hints explicitly: the directories reject tools with
// a missing title, and OpenAI requires readOnlyHint, destructiveHint and
// openWorldHint to be set. openWorldHint is false because each tool acts on
// one bounded private account, the caller's Google Search Console.
var (
	hintFalse = false
	hintTrue  = true
)

func readOnly(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, DestructiveHint: &hintFalse, OpenWorldHint: &hintFalse}
}

// idempotentWrite is a change that is harmless to repeat and removes nothing.
func idempotentWrite(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, IdempotentHint: true, DestructiveHint: &hintFalse, OpenWorldHint: &hintFalse}
}

func destructive(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, DestructiveHint: &hintTrue, OpenWorldHint: &hintFalse}
}

// registerTools adds every tool to srv.
func registerTools(srv *mcp.Server, deps Deps) {
	t := toolset{deps: deps}

	t.registerPropertyTools(srv)
	t.registerAnalyticsTools(srv)
	t.registerOverlapsTool(srv)
	t.registerInspectTool(srv)
	t.registerSitemapTools(srv)
}
