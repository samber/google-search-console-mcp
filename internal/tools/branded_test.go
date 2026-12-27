package tools

import (
	"slices"
	"testing"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

// brandedNote is what an empty branded answer must say, word for word.
const brandedNote = "Google gives branded data only for top-level properties with enough queries and impressions, " +
	"from 2026-02-21: subdomains and URL paths have none. An empty answer does not mean zero traffic."

func brandedFilterArgs() []map[string]any {
	return []map[string]any{{argDimension: dimBranded, argValue: brandedYes}}
}

func TestQueryAnalytics_ExplainsAnEmptyBrandedAnswer(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		args map[string]any
		rows []searchconsole.AnalyticsRow
		want []string
	}{
		// With no filter at all, this note replaces the one on missing data.
		"dimension": {map[string]any{argDimensions: []string{dimBranded}}, nil, []string{brandedNote}},
		"filter":    {map[string]any{argFilters: brandedFilterArgs()}, nil, []string{brandedNote}},
		"dimension, other filter": {map[string]any{
			argDimensions: []string{dimBranded}, argFilters: []map[string]any{{argDimension: dimCountry, argValue: testCountry}},
		}, nil, []string{brandedNote}},
		"rows": {map[string]any{argDimensions: []string{dimBranded}}, []searchconsole.AnalyticsRow{row(1, 10, 3, "BRANDED")}, nil},
		// Without branded, an empty answer keeps its own note.
		"no branded": {map[string]any{argDimensions: []string{dimDevice}}, nil, []string{noDataNote(DateRange{recentStart, recentEnd}, false)}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.analytics = pagedRows(tc.rows)
			tc.args[argProperty] = testDomain

			var out AnalyticsOutput

			h.ok(toolQueryAnalytics, tc.args, &out)

			if !slices.Equal(out.Notes, tc.want) {
				t.Errorf("notes = %q, want %q", out.Notes, tc.want)
			}
		})
	}
}

// TestCompareAnalytics_BrandedFilterWithoutTotalsIsNoData: Google keeps no
// branded data for most properties, so empty totals are never real zeros and
// no control request is worth sending.
func TestCompareAnalytics_BrandedFilterWithoutTotalsIsNoData(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	// Every request without a filter would answer: a control would find data.
	h.client.analytics = filteredZeros(func(string) bool { return true })

	var out CompareOutput

	h.ok(toolCompareAnalytics, map[string]any{argProperty: testDomain, argFilters: brandedFilterArgs(), argCompareWith: compareWithYear}, &out)

	if out.Totals != nil || out.EarlierTotals != nil || out.Summary != summaryNoData ||
		!slices.Equal(out.Notes, []string{brandedNote, brandedNote}) {
		t.Errorf("totals %+v %+v, summary %q, notes %q", out.Totals, out.EarlierTotals, out.Summary, out.Notes)
	}

	if n := len(h.client.sentQueries()); n != compareTotalRequests {
		t.Errorf("requests = %d, want the 2 of the totals", n)
	}
}

func TestCompareAnalytics_BrandedFilterOnePeriodWithoutData(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.analytics = onlyOnePeriod(func(s string) bool { return s == recentStart }, row(5, 50, 3))

	var out CompareOutput

	h.ok(toolCompareAnalytics, map[string]any{argProperty: testDomain, argFilters: brandedFilterArgs(), argCompareWith: compareWithYear}, &out)

	if out.Totals == nil || out.EarlierTotals != nil || !slices.Equal(out.Notes, []string{noHistoryNote, brandedNote}) ||
		out.Summary != "no data for the earlier period; clicks 5, impressions 50" {
		t.Errorf("totals %+v %+v, summary %q, notes %q", out.Totals, out.EarlierTotals, out.Summary, out.Notes)
	}
}

// TestCompareAnalytics_BrandedDimensionKeepsItsTotals: the totals do not group
// by branded, so they are real; only the empty rows get the note.
func TestCompareAnalytics_BrandedDimensionKeepsItsTotals(t *testing.T) {
	t.Parallel()

	args := map[string]any{argProperty: testDomain, argDimensions: []string{dimBranded}}

	for name, tc := range map[string]struct {
		rows []searchconsole.AnalyticsRow
		want []string
	}{
		"no rows":   {nil, []string{brandedNote}},
		"with rows": {[]searchconsole.AnalyticsRow{row(1, 10, 3, "BRANDED")}, []string{notePositionChange}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.analytics = totalsAndRows(row(499, 22098, 6), tc.rows)

			var out CompareOutput

			h.ok(toolCompareAnalytics, args, &out)

			if out.Totals == nil || out.EarlierTotals == nil || !slices.Equal(out.Notes, tc.want) {
				t.Errorf("totals %+v %+v, notes %q, want notes %q", out.Totals, out.EarlierTotals, out.Notes, tc.want)
			}
		})
	}
}
