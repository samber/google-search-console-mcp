package tools

import (
	"slices"
	"testing"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

// noHistoryNote is the note on an earlier period without impressions, word for word.
const noHistoryNote = "The earlier period has no impressions: the property may not have existed or been verified then. " +
	"Do not report this as growth."

// summaryNoData is the summary of two periods without impressions.
const summaryNoData = "no data in either period"

func TestCompareAnalytics_SummaryWithoutImpressions(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		now, before searchconsole.AnalyticsRow
		summary     string
		notes       []string
	}{
		"no history": {
			row(499, 22098, 6), row(0, 0, 0),
			"no data for the earlier period; clicks 499, impressions 22098; 1 of 1 rows",
			[]string{noHistoryNote},
		},
		"nothing at all": {row(0, 0, 0), row(0, 0, 0), summaryNoData + "; 1 of 1 rows", nil},
		"one impression before": {
			row(0, 2, 6), row(0, 1, 6),
			"clicks 0 to 0, impressions 1 to 2 (+100%); 1 of 1 rows", nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.analytics = func(q searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
				r := tc.before
				if q.StartDate == recentStart {
					r = tc.now
				}

				if len(q.Dimensions) > 0 {
					r.Keys = []string{testPage}
				}

				return searchconsole.AnalyticsResult{Rows: []searchconsole.AnalyticsRow{r}}
			}

			var out CompareOutput

			h.ok(toolCompareAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimPage}}, &out)

			if out.Summary != tc.summary {
				t.Errorf("summary = %q, want %q", out.Summary, tc.summary)
			}

			// Other notes may follow; this one is there or not.
			if got, want := slices.Contains(out.Notes, noHistoryNote), slices.Contains(tc.notes, noHistoryNote); got != want {
				t.Errorf("notes = %q, want the history note: %v", out.Notes, want)
			}

			if out.Totals == nil || out.EarlierTotals == nil || out.Totals.Impressions != tc.now.Impressions {
				t.Errorf("totals %+v %+v, want the numbers kept", out.Totals, out.EarlierTotals)
			}
		})
	}
}
