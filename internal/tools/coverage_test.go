package tools

import (
	"fmt"
	"maps"
	"testing"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

const (
	// totalClicks and totalImpressions are what the fake property holds in all.
	totalClicks      = 499.0
	totalImpressions = 9000.0
)

// totalsAndRows answers a request without dimension with the totals, any other
// one with rows paged like Google.
func totalsAndRows(totals searchconsole.AnalyticsRow, rows []searchconsole.AnalyticsRow) func(searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
	paged := pagedRows(rows)

	return func(q searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
		if len(q.Dimensions) == 0 {
			return searchconsole.AnalyticsResult{Rows: []searchconsole.AnalyticsRow{totals}}
		}

		return paged(q)
	}
}

// queriesOf returns the sent requests, told apart by their dimensions: the
// two requests of a call run in parallel, so their order is not fixed.
func queriesOf(t *testing.T, h *harness) (rows, totals searchconsole.AnalyticsQuery) {
	t.Helper()

	got := h.client.sentQueries()
	if len(got) != 2 {
		t.Fatalf("requests = %+v, want 2", got)
	}

	for _, q := range got {
		if len(q.Dimensions) == 0 {
			totals = q
		} else {
			rows = q
		}
	}

	return rows, totals
}

// wantCoverage checks the four fields of a coverage; a share of -1 stands for none.
func wantCoverage(t *testing.T, qc *QueryCoverage, clicksShare, impressionsShare, clicks, impressions float64) {
	t.Helper()

	if qc == nil {
		t.Fatal("query_coverage is missing")
	}

	got := func(p *float64) float64 {
		if p == nil {
			return -1
		}

		return *p
	}

	if got(qc.ClicksShare) != clicksShare || got(qc.ImpressionsShare) != impressionsShare || qc.TotalClicks != clicks || qc.TotalImpressions != impressions {
		t.Errorf("query_coverage = %+v (shares %v, %v), want shares %v, %v of %v clicks and %v impressions",
			qc, got(qc.ClicksShare), got(qc.ImpressionsShare), clicksShare, impressionsShare, clicks, impressions)
	}
}

func TestQueryAnalytics_ReportsQueryCoverage(t *testing.T) {
	t.Parallel()

	// 123 of 499 clicks and 4,500 of 9,000 impressions are in the visible rows.
	h := newHarness(t)
	h.client.analytics = totalsAndRows(row(totalClicks, totalImpressions, 6), []searchconsole.AnalyticsRow{
		row(100, 4000, 2, "alpha"), row(20, 400, 5, "beta"), row(3, 100, 9, "gamma"),
	})

	var out AnalyticsOutput

	h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}, argLimit: 2}, &out)

	wantCoverage(t, out.QueryCoverage, 0.2465, 0.5, totalClicks, totalImpressions)

	// The first page is cut here, in Google's order, and a next page exists.
	if len(out.Rows) != 2 || out.Rows[0][0] != "alpha" || out.NextCursor == "" {
		t.Errorf("rows = %v, cursor %q, want the first 2 rows and a cursor", out.Rows, out.NextCursor)
	}

	rows, totals := queriesOf(t, h)
	if rows.Limit != searchconsole.MaxRows || rows.Offset != 0 || totals.Limit != 1 || totals.Offset != 0 {
		t.Errorf("rows request %+v, totals request %+v", rows, totals)
	}
}

// TestQueryAnalytics_CoverageSumsBeforeThresholds: the share tells what the
// visible rows hold, not what the caller kept.
func TestQueryAnalytics_CoverageSumsBeforeThresholds(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.analytics = totalsAndRows(row(totalClicks, totalImpressions, 6), []searchconsole.AnalyticsRow{
		row(100, 4000, 2, "alpha"), row(20, 400, 5, "beta"), row(3, 100, 9, "gamma"),
	})

	var out AnalyticsOutput

	h.ok(toolQueryAnalytics, map[string]any{
		argProperty: testDomain, argDimensions: []string{dimQuery}, argMinImpressions: 300, argLimit: 1,
	}, &out)

	wantCoverage(t, out.QueryCoverage, 0.2465, 0.5, totalClicks, totalImpressions)

	if len(out.Rows) != 1 || out.NextCursor == "" {
		t.Errorf("rows = %v, cursor %q, want 1 row of 2 kept", out.Rows, out.NextCursor)
	}
}

func TestQueryAnalytics_CoverageCapsAtOneAndHandlesNoClicks(t *testing.T) {
	t.Parallel()

	rows := []searchconsole.AnalyticsRow{row(10, 100, 2, "alpha")}

	// Rows add up to more than the totals: Google counted them differently.
	h := newHarness(t)
	h.client.analytics = totalsAndRows(row(9, 50, 6), rows)

	var out AnalyticsOutput

	h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}, &out)

	wantCoverage(t, out.QueryCoverage, 1, 1, 9, 50)

	// No click in all: a share would divide by 0, so it is left out.
	out = AnalyticsOutput{}
	h = newHarness(t)
	h.client.analytics = totalsAndRows(row(0, 50, 6), []searchconsole.AnalyticsRow{row(0, 10, 2, "alpha")})

	h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}, &out)

	wantCoverage(t, out.QueryCoverage, -1, 0.2, 0, 50)
}

func TestQueryAnalytics_CoverageOnlyWhereItMeansSomething(t *testing.T) {
	t.Parallel()

	queryFilter := []map[string]any{{argDimension: dimQuery, argOperator: opNotRegex, argValue: "^brand"}}

	for name, args := range map[string]map[string]any{
		"no query dimension": {argDimensions: []string{dimPage}},
		"hour":               {argDimensions: []string{dimQuery, dimHour}},
		"query filter":       {argDimensions: []string{dimQuery}, argFilters: queryFilter},
		"no dimension":       {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			args[argProperty] = testDomain

			var out AnalyticsOutput

			h.ok(toolQueryAnalytics, args, &out)

			if out.QueryCoverage != nil || len(h.client.sentQueries()) != 1 {
				t.Errorf("query_coverage = %+v after %d requests, want none after 1", out.QueryCoverage, len(h.client.sentQueries()))
			}
		})
	}

	t.Run("next page", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		h.client.analytics = pagedRows([]searchconsole.AnalyticsRow{row(2, 10, 1, "a"), row(1, 10, 1, "b")})

		args := map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}, argLimit: 1}

		var out AnalyticsOutput

		h.ok(toolQueryAnalytics, args, &out)

		args["cursor"] = out.NextCursor

		// The first page sent 2 requests: the second sends 1, through Google's offset.
		before := len(h.client.sentQueries())

		out = AnalyticsOutput{}

		h.ok(toolQueryAnalytics, args, &out)

		if out.QueryCoverage != nil || len(h.client.sentQueries())-before != 1 {
			t.Errorf("query_coverage = %+v after %d requests, want none after 1", out.QueryCoverage, len(h.client.sentQueries())-before)
		}

		if len(out.Rows) != 1 || out.Rows[0][0] != "b" {
			t.Errorf("rows = %v, want b", out.Rows)
		}
	})
}

// TestQueryAnalytics_CoverageNeedsEveryRow: at Google's maximum the sum would
// be too low, so no share is given.
func TestQueryAnalytics_CoverageNeedsEveryRow(t *testing.T) {
	t.Parallel()

	rows := make([]searchconsole.AnalyticsRow, searchconsole.MaxRows)
	for i := range rows {
		rows[i] = row(1, 10, 5, fmt.Sprintf("q%d", i))
	}

	h := newHarness(t)
	h.client.analytics = totalsAndRows(row(totalClicks, totalImpressions, 6), rows)

	var out AnalyticsOutput

	h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}, &out)

	if out.QueryCoverage != nil || len(out.Rows) != defaultAnalyticsLimit || out.NextCursor == "" {
		t.Errorf("query_coverage = %+v, %d rows, cursor %q", out.QueryCoverage, len(out.Rows), out.NextCursor)
	}
}

// TestQueryAnalytics_CoverageTotalsFollowTheRows: with a page dimension Google
// counts by page, so the totals must too, unless the caller chose.
func TestQueryAnalytics_CoverageTotalsFollowTheRows(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		aggregation, wantRows, wantTotals string
	}{
		"default":       {"", "", googleAggregationByPage},
		"auto":          {aggregationAuto, aggregationAuto, googleAggregationByPage},
		aggregationPage: {aggregationPage, googleAggregationByPage, googleAggregationByPage},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.analytics = totalsAndRows(row(totalClicks, totalImpressions, 6), []searchconsole.AnalyticsRow{row(1, 10, 5, "a", testPage)})

			args := map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery, dimPage}}
			if tc.aggregation != "" {
				args[argAggregation] = tc.aggregation
			}

			h.ok(toolQueryAnalytics, args, nil)

			rows, totals := queriesOf(t, h)
			if rows.Aggregation != tc.wantRows || totals.Aggregation != tc.wantTotals {
				t.Errorf("aggregation: rows %q totals %q, want %q and %q", rows.Aggregation, totals.Aggregation, tc.wantRows, tc.wantTotals)
			}
		})
	}

	t.Run("no page dimension", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		h.client.analytics = totalsAndRows(row(totalClicks, totalImpressions, 6), []searchconsole.AnalyticsRow{row(1, 10, 5, "a")})

		h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}, nil)

		if _, totals := queriesOf(t, h); totals.Aggregation != "" {
			t.Errorf("totals aggregation = %q, want the caller's", totals.Aggregation)
		}
	})
}

func TestQueryAnalytics_CoverageFailsWithItsRequests(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.setErr(methodQuery, searchconsole.ErrNoAccess)
	h.fail(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}, msgNoAccess)
}

func TestCompareAnalytics_ReportsQueryCoverage(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.analytics = twoPeriods(recentStart,
		[]searchconsole.AnalyticsRow{row(10, 100, 7, queryFell), row(9, 50, 3, "new"), row(5, 100, 2, queryGrew)},
		[]searchconsole.AnalyticsRow{row(40, 200, 4, queryFell), row(2, 80, 6, queryGrew), row(1, 9, 9, "gone")})

	var out CompareOutput

	h.ok(toolCompareAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}, &out)

	// Totals: 90 clicks and 1,000 impressions now, 120 and 1,000 before.
	wantCoverage(t, out.QueryCoverage, 0.2667, 0.25, 90, 1000)
	wantCoverage(t, out.EarlierQueryCoverage, 0.3583, 0.289, 120, 1000)

	if n := len(h.client.sentQueries()); n != compareRequests {
		t.Errorf("requests = %d, want the %d of a comparison", n, compareRequests)
	}

	byPage := func(extra map[string]any) CompareOutput {
		args := map[string]any{argProperty: testDomain}
		maps.Copy(args, extra)

		var o CompareOutput

		h.ok(toolCompareAnalytics, args, &o)

		return o
	}

	for name, extra := range map[string]map[string]any{
		"page dimension":  {argDimensions: []string{dimQuery, dimPage}},
		"other dimension": {argDimensions: []string{dimCountry}},
		"query filter": {
			argDimensions: []string{dimQuery},
			argFilters:    []map[string]any{{argDimension: dimQuery, argOperator: opNotRegex, argValue: "^brand"}},
		},
		"no dimension": {},
	} {
		if o := byPage(extra); o.QueryCoverage != nil || o.EarlierQueryCoverage != nil {
			t.Errorf("%s: coverage = %+v, %+v, want none", name, o.QueryCoverage, o.EarlierQueryCoverage)
		}
	}
}

// TestCompareAnalytics_CoverageNeedsEveryRowOfThePeriod: each period applies
// the maximum rule alone.
func TestCompareAnalytics_CoverageNeedsEveryRowOfThePeriod(t *testing.T) {
	t.Parallel()

	full := make([]searchconsole.AnalyticsRow, searchconsole.MaxRows)
	for i := range full {
		full[i] = row(1, 10, 5, fmt.Sprintf("q%d", i))
	}

	h := newHarness(t)
	h.client.analytics = twoPeriods(recentStart, []searchconsole.AnalyticsRow{row(10, 100, 7, "a")}, full)

	var out CompareOutput

	h.ok(toolCompareAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}, &out)

	if out.QueryCoverage == nil || out.EarlierQueryCoverage != nil {
		t.Errorf("coverage = %+v, earlier %+v, want the recent period only", out.QueryCoverage, out.EarlierQueryCoverage)
	}
}
