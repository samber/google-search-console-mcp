package tools

import (
	"testing"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

func TestAnalytics_SearchAppearanceIsTheOnlyDimension(t *testing.T) {
	t.Parallel()

	for _, tool := range []string{toolQueryAnalytics, toolCompareAnalytics} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.fail(tool, map[string]any{argProperty: testDomain, argDimensions: []string{dimAppearance, dimQuery}},
				"search_appearance must be the only dimension")

			if n := h.client.callsOf(methodQuery); n != 0 {
				t.Errorf("Google calls = %d, want 0", n)
			}
		})
	}
}

func TestListSitemaps_Google400(t *testing.T) {
	t.Parallel()

	const indexRefused = "Google cannot list this sitemap index: it may still be pending, or not be an index. " +
		"Call list_sitemaps without sitemap_index and check its pending and index fields"

	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"sitemap index": {map[string]any{argProperty: testDomain, "sitemap_index": testSitemap}, indexRefused},
		"no index":      {map[string]any{argProperty: testDomain}, msgInvalidArgument},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.setErr(methodSitemaps, searchconsole.ErrInvalidArgument)
			h.fail(toolListSitemaps, tc.args, tc.want)

			if n := h.client.callsOf(methodSitemaps); n != 1 {
				t.Errorf("Google calls = %d, want 1", n)
			}
		})
	}
}
