package tools

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

const (
	siteURL = "https://www.example.com"
	// pageA to pageD are pages of the fake site.
	pageA = siteURL + "/a"
	pageB = siteURL + "/b"
	pageC = siteURL + "/c"
	pageD = siteURL + "/d"
)

// overlapRows answers the one request of find_query_overlaps with these rows.
func (f *fakeClient) overlapRows(rows ...searchconsole.AnalyticsRow) {
	f.analytics = func(searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
		return searchconsole.AnalyticsResult{Rows: slices.Clone(rows)}
	}
}

// overlaps runs the tool and returns its output.
func overlaps(t *testing.T, h *harness, extra map[string]any) OverlapsOutput {
	t.Helper()

	args := map[string]any{argProperty: testDomain}
	maps.Copy(args, extra)

	var out OverlapsOutput

	h.ok(toolFindOverlaps, args, &out)

	return out
}

func overlapQueries(out OverlapsOutput) []string {
	names := make([]string, 0, len(out.Overlaps))
	for _, o := range out.Overlaps {
		names = append(names, o.Query)
	}

	return names
}

// TestFindOverlaps_SendsOneRequest: the whole point is 1 request and a short
// answer, whatever the input.
func TestFindOverlaps_SendsOneRequest(t *testing.T) {
	t.Parallel()

	for name, extra := range map[string]map[string]any{
		"defaults": {},
		"all arguments": {
			argStartDate: testDay, argEndDate: testEnd, argLimit: 5, argMinImpressions: 50,
			argFilters: []map[string]any{{argDimension: dimCountry, argValue: testCountry}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.overlapRows(row(1, 100, 5, "q", pageA), row(1, 100, 5, "q", pageB))

			overlaps(t, h, extra)

			got := h.client.sentQueries()
			if len(got) != 1 {
				t.Fatalf("requests = %+v, want 1", got)
			}

			q := got[0]
			if !slices.Equal(q.Dimensions, []string{dimQuery, dimPage}) || q.Type != typeWeb || q.Limit != searchconsole.MaxRows || q.Offset != 0 {
				t.Errorf("request = %+v, want web, query and page, every row", q)
			}
		})
	}

	h := newHarness(t)
	h.client.overlapRows()

	overlaps(t, h, map[string]any{argStartDate: testDay, argEndDate: testEnd})

	if q := h.client.sentQueries()[0]; q.StartDate != testDay || q.EndDate != testEnd {
		t.Errorf("days = %s to %s", q.StartDate, q.EndDate)
	}

	h = newHarness(t)
	h.client.overlapRows()

	if out := overlaps(t, h, nil); out.Period != (DateRange{recentStart, recentEnd}) {
		t.Errorf("default period = %+v, want the 28 days of the other tools", out.Period)
	}
}

func TestFindOverlaps_MergesFragmentsAndWeightsPositions(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	// 2 URLs that differ by their fragment are 1 page: 40 impressions at an
	// average of (10*2 + 30*4) / 40 = 3.5.
	h.client.overlapRows(
		row(1, 10, 2, "q", pageA+"#intro"),
		row(2, 30, 4, "q", pageA+"#usage"),
		row(0, 60, 8, "q", pageB),
	)

	out := overlaps(t, h, nil)

	want := []Overlap{{
		Query: "q", Clicks: 3, Impressions: 100, PageCount: 2,
		Pages: [][]any{{pageB, 0.0, 60.0, 8.0}, {pageA, 3.0, 40.0, 3.5}},
	}}
	if !reflect.DeepEqual(out.Overlaps, want) || !slices.Equal(out.Columns, []string{"page", "clicks", "impressions", "position"}) {
		t.Errorf("overlaps = %+v, columns %v, want %+v", out.Overlaps, out.Columns, want)
	}
}

func TestFindOverlaps_NeedsTwoPagesAndAShare(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.overlapRows(
		row(1, 100, 5, "alone", pageA),
		// The same page twice, with fragments, is still 1 page.
		row(1, 50, 5, "alone", pageA+"#x"),
		// Exactly 20% of the impressions on the second page: kept.
		row(1, 80, 5, "at the edge", pageA), row(1, 20, 6, "at the edge", pageB),
		// 19%: not a competition.
		row(1, 81, 5, "below", pageA), row(1, 19, 6, "below", pageB),
	)

	out := overlaps(t, h, nil)
	if got := overlapQueries(out); !slices.Equal(got, []string{"at the edge"}) || out.MatchingQueries != 1 {
		t.Errorf("queries = %v, matching %d, want only the one at 20%%", got, out.MatchingQueries)
	}
}

func TestFindOverlaps_MinImpressions(t *testing.T) {
	t.Parallel()

	rows := []searchconsole.AnalyticsRow{
		row(0, 10, 5, "nineteen", pageA), row(0, 9, 5, "nineteen", pageB),
		row(0, 10, 5, "twenty", pageA), row(0, 10, 5, "twenty", pageB),
		row(0, 30, 5, "forty", pageA), row(0, 10, 5, "forty", pageB),
	}

	for name, tc := range map[string]struct {
		extra map[string]any
		want  []string
	}{
		// The default is 20: the sum of the pages counts, and it is reached, not exceeded.
		"default": {nil, []string{"forty", "twenty"}},
		"higher":  {map[string]any{argMinImpressions: 40}, []string{"forty"}},
		"lower":   {map[string]any{argMinImpressions: 1}, []string{"forty", "nineteen", "twenty"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.overlapRows(rows...)

			got := overlapQueries(overlaps(t, h, tc.extra))
			slices.Sort(got)

			if !slices.Equal(got, tc.want) {
				t.Errorf("queries = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFindOverlaps_SkipsQueriesWhereTheSiteHoldsTheTop(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.overlapRows(
		// Both main pages at position 3 or better: the site holds the results.
		row(1, 100, 1, "owned", pageA), row(1, 90, 3, "owned", pageB), row(1, 80, 9, "owned", pageC),
		// The second page is just below the line.
		row(1, 100, 1, "contested", pageA), row(1, 90, 3.01, "contested", pageB),
		// A third page at the top does not count: only the 2 with most impressions do.
		row(1, 100, 8, "weak pair", pageA), row(1, 90, 8, "weak pair", pageB), row(1, 80, 1, "weak pair", pageC),
	)

	out := overlaps(t, h, nil)
	if got := overlapQueries(out); !slices.Equal(got, []string{"weak pair", "contested"}) {
		t.Errorf("queries = %v, want weak pair then contested", got)
	}

	if out.SkippedTopResults != 1 || out.MatchingQueries != 2 {
		t.Errorf("skipped %d, matching %d, want 1 and 2", out.SkippedTopResults, out.MatchingQueries)
	}
}

func TestFindOverlaps_OrdersCapsAndCounts(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.overlapRows(
		// Impressions outside the first page: 120.
		row(5, 100, 5, "many pages", pageA), row(1, 50, 6, "many pages", pageB), row(1, 40, 7, "many pages", pageC), row(1, 30, 8, "many pages", pageD),
		// 100: ties with "tie a" and "tie b", ordered by query.
		row(0, 200, 5, "tie b", pageA), row(0, 100, 5, "tie b", pageB),
		row(0, 200, 5, "tie a", pageA), row(0, 100, 5, "tie a", pageB),
		// 200 outside the first page: first.
		row(0, 200, 5, "head to head", pageB), row(0, 200, 5, "head to head", pageA),
	)

	out := overlaps(t, h, nil)

	want := []string{"head to head", "many pages", "tie a", "tie b"}
	if got := overlapQueries(out); !slices.Equal(got, want) || out.MatchingQueries != 4 {
		t.Fatalf("queries = %v, matching %d, want %v", got, out.MatchingQueries, want)
	}

	// Equal impressions: the page order follows the URL.
	if got := out.Overlaps[0].Pages; got[0][0] != pageA || got[1][0] != pageB {
		t.Errorf("pages of a tie = %v, want %s then %s", got, pageA, pageB)
	}

	// 4 pages, 3 shown, all counted in the page count and in the sums.
	many := out.Overlaps[1]
	if many.PageCount != 4 || len(many.Pages) != 3 || many.Impressions != 220 || many.Clicks != 8 || many.Pages[2][0] != pageC {
		t.Errorf("many pages = %+v, want 4 pages counted, 3 shown, 220 impressions", many)
	}

	limited := overlaps(t, h, map[string]any{argLimit: 2})
	if got := overlapQueries(limited); !slices.Equal(got, want[:2]) || limited.MatchingQueries != 4 {
		t.Errorf("limited queries = %v, matching %d", got, limited.MatchingQueries)
	}

	if want := "2 of 4 queries with competing pages, 2026-11-26 to 2026-12-23"; limited.Summary != want {
		t.Errorf("summary = %q, want %q", limited.Summary, want)
	}
}

func TestFindOverlaps_PassesFiltersToGoogle(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.overlapRows()

	overlaps(t, h, map[string]any{argFilters: []map[string]any{{argDimension: dimQuery, argOperator: opNotRegex, argValue: "^example"}}})

	want := []searchconsole.Filter{{Dimension: "query", Operator: "excludingRegex", Expression: "^example"}}
	if got := h.client.sentQueries(); len(got) != 1 || !reflect.DeepEqual(got[0].Filters, want) {
		t.Errorf("filters = %+v, want %+v", got, want)
	}
}

func TestFindOverlaps_RefusesBadInput(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"social profile":  {map[string]any{argProperty: testPlatform}, "platform property"},
		"no property":     {map[string]any{argProperty: "example.com"}, "property must look like"},
		"limit":           {map[string]any{argLimit: 101}, "limit must be between 1 and 100"},
		"negative limit":  {map[string]any{argLimit: -1}, "limit must be between 1 and 100"},
		"min impressions": {map[string]any{argMinImpressions: -5}, "min_impressions must be 1 or more"},
		"dates reversed":  {map[string]any{argStartDate: "2026-12-05", argEndDate: testDay}, "must not be after"},
		"filter":          {map[string]any{argFilters: []map[string]any{{argDimension: "city", argValue: "a"}}}, "dimension must be"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			args := map[string]any{argProperty: testDomain}
			maps.Copy(args, tc.args)

			res := h.call(toolFindOverlaps, args)
			if !res.IsError || !strings.Contains(resultText(res), tc.want) {
				t.Errorf("error = %q (isError %v), want %q", resultText(res), res.IsError, tc.want)
			}

			if n := h.client.callsOf(methodQuery); n != 0 {
				t.Errorf("Google calls = %d, want 0", n)
			}
		})
	}
}

func TestFindOverlaps_Notes(t *testing.T) {
	t.Parallel()

	t.Run("maximum", func(t *testing.T) {
		t.Parallel()

		rows := make([]searchconsole.AnalyticsRow, searchconsole.MaxRows)
		for i := range rows {
			rows[i] = row(1, 10, 5, fmt.Sprintf("q%d", i), pageA)
		}

		h := newHarness(t)
		h.client.overlapRows(rows...)

		if out := overlaps(t, h, nil); !slices.Equal(out.Notes, []string{noteTruncated}) {
			t.Errorf("notes = %q, want the truncation", out.Notes)
		}
	})

	t.Run("no data", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		h.client.overlapRows()

		out := overlaps(t, h, nil)
		if want := []string{noDataNote(DateRange{recentStart, recentEnd}, false)}; !slices.Equal(out.Notes, want) || len(out.Overlaps) != 0 {
			t.Errorf("notes = %q, overlaps %v, want the no-data note", out.Notes, out.Overlaps)
		}
	})

	t.Run("no data with a filter", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		h.client.overlapRows()

		out := overlaps(t, h, map[string]any{argFilters: []map[string]any{{argDimension: dimCountry, argValue: testCountry}}})
		if len(out.Notes) != 0 {
			t.Errorf("notes = %q, want none: the filter may explain it", out.Notes)
		}
	})

	t.Run("nothing found", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		h.client.overlapRows(row(1, 100, 5, "alone", pageA))

		out := overlaps(t, h, nil)
		if len(out.Notes) != 0 || out.Overlaps == nil || out.Summary != "0 of 0 queries with competing pages, 2026-11-26 to 2026-12-23" {
			t.Errorf("summary %q, notes %q, overlaps %#v", out.Summary, out.Notes, out.Overlaps)
		}
	})
}

// TestFindOverlaps_TextIsBounded: queries and URLs are strangers' text.
func TestFindOverlaps_TextIsBounded(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.overlapRows(row(1, 100, 5, "a\x1b[31m\nb", pageA), row(1, 100, 5, "a\x1b[31m\nb", pageB))

	out := overlaps(t, h, nil)
	if len(out.Overlaps) != 1 || strings.ContainsAny(out.Overlaps[0].Query, "\x1b\n") {
		t.Errorf("overlaps = %+v, want control characters dropped", out.Overlaps)
	}
}
