package tools

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

const (
	argAscending   = "ascending"
	argMinPosition = "min_position"
	argMaxPosition = "max_position"
	// pageLow is the worse placed of two pages.
	pageLow = "low"
	// pageTop is the better placed one.
	pageTop = "top"
)

func answer(rows ...searchconsole.AnalyticsRow) func(searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
	return func(searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
		return searchconsole.AnalyticsResult{Rows: slices.Clone(rows)}
	}
}

func TestPosition_NullWithoutImpressions(t *testing.T) {
	t.Parallel()

	t.Run("query row", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		h.client.analytics = answer(row(0, 0, 0, testDay))

		var out AnalyticsOutput

		h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimDate}}, &out)

		if want := [][]any{{testDay, 0.0, 0.0, 0.0, nil}}; !reflect.DeepEqual(out.Rows, want) {
			t.Errorf("rows = %v, want %v", out.Rows, want)
		}
	})

	t.Run("compare totals and rows", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		h.client.analytics = answer(row(0, 0, 0, "alpha"))

		var out CompareOutput

		res := h.ok(toolCompareAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}, &out)

		if n := strings.Count(contentJSON(res), `"position":null`); n != 2 {
			t.Errorf("%d null positions in the totals, want 2: %s", n, contentJSON(res))
		}

		if want := [][]any{{"alpha", 0.0, 0.0, 0.0, 0.0, 0.0, 0.0, nil, nil, nil}}; !reflect.DeepEqual(out.Rows, want) {
			t.Errorf("rows = %v, want %v", out.Rows, want)
		}
	})

	t.Run("compare totals without a row", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		h.client.analytics = filteredZeros(func(string) bool { return true })

		res := h.ok(toolCompareAnalytics, filteredArgs(), nil)

		// Image search has positions: they are null, not left out.
		if n := strings.Count(contentJSON(res), `"position":null`); n != 2 {
			t.Errorf("%d null positions, want 2: %s", n, contentJSON(res))
		}
	})
}

func TestPosition_NullRowsAndThresholdsAndOrder(t *testing.T) {
	t.Parallel()

	rows := []searchconsole.AnalyticsRow{row(0, 0, 0, "none"), row(1, 10, 8, pageLow), row(1, 10, 2, pageTop)}

	for name, tc := range map[string]struct {
		args map[string]any
		want []any
	}{
		argMaxPosition: {map[string]any{argMaxPosition: 20}, []any{pageLow, pageTop}},
		argMinPosition: {map[string]any{argMinPosition: 1}, []any{pageLow, pageTop}},
		"ascending":    {map[string]any{argOrderBy: metricPosition, argAscending: true}, []any{pageTop, pageLow, "none"}},
		"descending":   {map[string]any{argOrderBy: metricPosition}, []any{pageLow, pageTop, "none"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.analytics = pagedRows(rows)
			tc.args[argProperty], tc.args[argDimensions] = testDomain, []string{dimPage}

			var out AnalyticsOutput

			h.ok(toolQueryAnalytics, tc.args, &out)

			got := []any{}
			for _, r := range out.Rows {
				got = append(got, r[0])
			}

			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("rows = %v, want %v", got, tc.want)
			}
		})
	}
}
