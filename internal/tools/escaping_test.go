package tools

import (
	"strings"
	"testing"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

func TestToolText_KeepsHTMLCharactersLiteral(t *testing.T) {
	t.Parallel()

	const raw = "https://search.google.com/inspect?a=1&id=<x>"

	h := newHarness(t)
	h.client.inspection = searchconsole.Inspection{Link: raw}
	h.client.analytics = answer(row(1, 10, 3, raw))
	h.client.sitemaps = []searchconsole.Sitemap{{URL: raw}}

	for tool, args := range map[string]map[string]any{
		toolInspectURLs:      {argProperty: testDomain, argURLs: []string{testPage}},
		toolQueryAnalytics:   {argProperty: testDomain, argDimensions: []string{dimPage}},
		toolCompareAnalytics: {argProperty: testDomain, argDimensions: []string{dimPage}},
		toolListSitemaps:     {argProperty: testDomain},
	} {
		res := h.ok(tool, args, nil)

		text := resultText(res)
		if !strings.Contains(text, raw) || strings.Contains(text, `\u00`) || strings.HasSuffix(text, "\n") {
			t.Errorf("%s: text = %q", tool, text)
		}
	}
}
