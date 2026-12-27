package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

const (
	// recentStart is the first day of the default recent period of the harness.
	recentStart = "2026-11-26"
	// recentEnd is its last day.
	recentEnd = "2026-12-23"
	// yearAgoNote is the note for the period 52 weeks before the default one.
	yearAgoNote = "Google returned no data for 2025-11-27 to 2025-12-24: do not report it as zero traffic. " +
		"The property may have been added later, or the period may be older than the 16 months Google keeps."
	recentNote = "Google returned no data for 2026-11-26 to 2026-12-23: do not report it as zero traffic. " +
		"The property may have been added later, or the period may be older than the 16 months Google keeps."
)

// onlyOnePeriod answers the totals of one period and nothing for the other.
// With rows, the period also answers them.
func onlyOnePeriod(withData func(start string) bool, totals searchconsole.AnalyticsRow, rows ...searchconsole.AnalyticsRow) func(searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
	return func(q searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
		switch {
		case !withData(q.StartDate):
			return searchconsole.AnalyticsResult{}
		case len(q.Dimensions) == 0:
			return searchconsole.AnalyticsResult{Rows: []searchconsole.AnalyticsRow{totals}}
		}

		return searchconsole.AnalyticsResult{Rows: slices.Clone(rows)}
	}
}

func TestCompareAnalytics_PeriodWithoutDataIsNotZeroTraffic(t *testing.T) {
	t.Parallel()

	totals := row(499, 22098, 6)
	recentOnly := func(start string) bool { return start == recentStart }
	earlierOnly := func(start string) bool { return start != recentStart }

	for name, tc := range map[string]struct {
		withData         func(string) bool
		summary          string
		notes            []string
		recent, earlier  bool
		args             map[string]any
		wantTotalsAbsent string
	}{
		"earlier": {
			recentOnly, "clicks 499, impressions 22098; no data for the earlier period",
			[]string{yearAgoNote},
			true, false,
			map[string]any{argCompareWith: compareWithYear},
			"earlier_totals",
		},
		"recent": {
			earlierOnly, "no data for the recent period; earlier clicks 499, impressions 22098",
			[]string{recentNote},
			false, true,
			map[string]any{argCompareWith: compareWithYear},
			"totals",
		},
		"both": {
			func(string) bool { return false }, "no data for either period",
			[]string{recentNote, yearAgoNote},
			false, false,
			map[string]any{argCompareWith: compareWithYear},
			"totals",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.analytics = onlyOnePeriod(tc.withData, totals)
			tc.args[argProperty] = testDomain

			var out CompareOutput

			res := h.ok(toolCompareAnalytics, tc.args, &out)

			if out.Summary != tc.summary {
				t.Errorf("summary = %q, want %q", out.Summary, tc.summary)
			}

			if (out.Totals != nil) != tc.recent || (out.EarlierTotals != nil) != tc.earlier {
				t.Errorf("totals = %+v, earlier %+v", out.Totals, out.EarlierTotals)
			}

			// A period without data is absent from the JSON, never a block of zeros.
			raw, err := json.Marshal(res.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}

			if name != "recent" && name != "both" && strings.Contains(string(raw), `"`+tc.wantTotalsAbsent+`"`) {
				t.Errorf("%s is in %s", tc.wantTotalsAbsent, raw)
			}

			if !slices.Equal(out.Notes, tc.notes) {
				t.Errorf("notes = %q, want %q", out.Notes, tc.notes)
			}

			if n := len(h.client.sentQueries()); n != compareTotalRequests {
				t.Errorf("requests = %d, want the 2 of the totals, with no control", n)
			}
		})
	}
}

// TestCompareAnalytics_NoRowsWithoutDataForAPeriod: rows of one period only
// would read as a total loss or a total gain.
func TestCompareAnalytics_NoRowsWithoutDataForAPeriod(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.analytics = onlyOnePeriod(func(s string) bool { return s == recentStart }, row(499, 22098, 6), row(5, 50, 3, "alpha"))

	var out CompareOutput

	h.ok(toolCompareAnalytics, map[string]any{
		argProperty: testDomain, argCompareWith: compareWithYear, argDimensions: []string{dimQuery},
	}, &out)

	if out.Columns != nil || out.Rows != nil || out.MatchingRows != 0 || out.QueryCoverage != nil || out.EarlierQueryCoverage != nil {
		t.Errorf("columns %v, rows %v, matching %d, coverage %+v %+v; want none of them", out.Columns, out.Rows, out.MatchingRows, out.QueryCoverage, out.EarlierQueryCoverage)
	}

	if out.Summary != "clicks 499, impressions 22098; no data for the earlier period" {
		t.Errorf("summary = %q", out.Summary)
	}
}

func TestCompareAnalytics_NoDataNoteForGenerativeAI(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.analytics = onlyOnePeriod(func(s string) bool { return s == recentStart }, row(5, 50, 3))

	var out CompareOutput

	h.ok(toolCompareAnalytics, map[string]any{argProperty: testDomain, argCompareWith: compareWithYear, argGenerativeAI: true}, &out)

	if want := []string{yearAgoNote + " Generative AI data starts on 2026-05-18."}; !slices.Equal(out.Notes, want) {
		t.Errorf("notes = %q, want %q", out.Notes, want)
	}
}

// filteredZeros answers nothing for a filtered request, and for the others
// (the controls) a row in the periods that hasData accepts.
func filteredZeros(hasData func(start string) bool) func(searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
	return func(q searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
		if len(q.Filters) > 0 || !hasData(q.StartDate) {
			return searchconsole.AnalyticsResult{}
		}

		return searchconsole.AnalyticsResult{Rows: []searchconsole.AnalyticsRow{row(499, 22098, 6)}}
	}
}

func filteredArgs() map[string]any {
	return map[string]any{
		argProperty: testDomain, argFilters: []map[string]any{{argDimension: dimCountry, argValue: testCountry}},
		argSearchType: typeImage, argCompareWith: compareWithYear,
	}
}

// TestCompareAnalytics_FilteredZeroNeedsAControl: with a filter, 0 rows can be
// real zeros, so 1 request without filter tells whether the period has data.
func TestCompareAnalytics_FilteredZerosAreRealWhenThePeriodHasData(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.analytics = filteredZeros(func(string) bool { return true })

	var out CompareOutput

	h.ok(toolCompareAnalytics, filteredArgs(), &out)

	if out.Totals == nil || out.EarlierTotals == nil || out.Summary != "clicks 0 to 0, impressions 0 to 0" || len(out.Notes) != 0 {
		t.Errorf("totals %+v %+v, summary %q, notes %q; want today's zeros", out.Totals, out.EarlierTotals, out.Summary, out.Notes)
	}

	// 2 totals, then 2 controls, with the dates and type of the call and no filter.
	controls := 0

	for _, q := range h.client.sentQueries() {
		if len(q.Filters) == 0 {
			controls++

			if q.Limit != 1 || len(q.Dimensions) != 0 || q.Type != typeImage || q.Aggregation != "" {
				t.Errorf("control = %+v", q)
			}
		}
	}

	if controls != 2 || len(h.client.sentQueries()) != 4 {
		t.Errorf("requests = %+v, want 2 totals and 2 controls", h.client.sentQueries())
	}
}

func TestCompareAnalytics_FilteredZeroIsNoDataWhenTheControlHasNone(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.analytics = filteredZeros(func(s string) bool { return s == recentStart })

	var out CompareOutput

	h.ok(toolCompareAnalytics, filteredArgs(), &out)

	if out.EarlierTotals != nil || out.Totals == nil || !slices.Equal(out.Notes, []string{yearAgoNote}) {
		t.Fatalf("totals %+v %+v, notes %q; want no data for the earlier period", out.Totals, out.EarlierTotals, out.Notes)
	}

	// The recent period holds zeros for this filter: its control found data.
	if out.Totals.Clicks != 0 || out.Summary != "clicks 0, impressions 0; no data for the earlier period" {
		t.Errorf("recent totals %+v, summary %q", out.Totals, out.Summary)
	}
}

func TestQueryAnalytics_NoDataNote(t *testing.T) {
	t.Parallel()

	const dayNote = "Google returned no data for 2026-11-26 to 2026-12-23: do not report it as zero traffic. " +
		"The property may have been added later, or the period may be older than the 16 months Google keeps."

	empty := func(searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
		return searchconsole.AnalyticsResult{}
	}

	for name, tc := range map[string]struct {
		args map[string]any
		want []string
	}{
		"no data":       {map[string]any{argDimensions: []string{dimDate}}, []string{dayNote}},
		"totals":        {map[string]any{}, []string{dayNote}},
		"by query":      {map[string]any{argDimensions: []string{dimQuery}}, []string{dayNote}},
		"with a filter": {map[string]any{argFilters: []map[string]any{{argDimension: dimCountry, argValue: testCountry}}}, nil},
		"generative ai": {map[string]any{argGenerativeAI: true}, []string{dayNote + " Generative AI data starts on 2026-05-18."}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.analytics = empty
			tc.args[argProperty] = testDomain

			var out AnalyticsOutput

			h.ok(toolQueryAnalytics, tc.args, &out)

			if !slices.Equal(out.Notes, tc.want) {
				t.Errorf("notes = %q, want %q", out.Notes, tc.want)
			}
		})
	}

	t.Run("thresholds emptied the rows", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		h.client.analytics = pagedRows([]searchconsole.AnalyticsRow{row(1, 10, 5, "alpha")})

		var out AnalyticsOutput

		h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}, argMinImpressions: 1000}, &out)

		if len(out.Rows) != 0 || len(out.Notes) != 0 {
			t.Errorf("rows %v, notes %q; want no rows and no note", out.Rows, out.Notes)
		}
	})

	t.Run("a later page", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		h.client.analytics = pagedRows([]searchconsole.AnalyticsRow{row(2, 10, 5, "a"), row(1, 10, 5, "b")})

		args := map[string]any{argProperty: testDomain, argDimensions: []string{dimPage}, argLimit: 1}

		var out AnalyticsOutput

		h.ok(toolQueryAnalytics, args, &out)

		args["cursor"] = out.NextCursor
		h.client.analytics = empty
		out = AnalyticsOutput{}

		h.ok(toolQueryAnalytics, args, &out)

		if len(out.Notes) != 0 {
			t.Errorf("notes = %q, want none on a later page", out.Notes)
		}
	})
}
