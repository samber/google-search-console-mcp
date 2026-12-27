package tools

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

const (
	// testDay and testPastDay start the periods the tests choose.
	testDay     = "2026-12-01"
	testPastDay = "2026-11-01"
	// queryFell and queryGrew are the queries that moved between two periods.
	queryFell = "fell"
	queryGrew = "grew"
	// testCountry is a country code the tests filter on.
	testCountry = "fra"
	// testEnd is the last day of the periods the tests choose.
	testEnd           = "2026-12-07"
	argGenerativeAI   = "generative_ai"
	argMinImpressions = "min_impressions"
	// typeImage is a search type that is only a value here.
	typeImage = "image"
	// msgNoAIQuery is the start of the refusal of generative_ai with query data.
	msgNoAIQuery = "generative_ai has no query, search_appearance or branded data"
)

// row is an analytics row with its CTR computed.
func row(clicks, impressions, position float64, keys ...string) searchconsole.AnalyticsRow {
	r := searchconsole.AnalyticsRow{Keys: keys, Clicks: clicks, Impressions: impressions, Position: position}
	if impressions > 0 {
		r.CTR = clicks / impressions
	}

	return r
}

// pagedRows answers like Google: rows from Offset, at most Limit of them.
func pagedRows(rows []searchconsole.AnalyticsRow) func(searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
	return func(q searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
		start := min(q.Offset, len(rows))

		return searchconsole.AnalyticsResult{Rows: slices.Clone(rows[start:min(start+q.Limit, len(rows))]), Aggregation: "byProperty"}
	}
}

func TestQueryAnalytics_Defaults(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	var out AnalyticsOutput

	h.ok(toolQueryAnalytics, queryArgs(), &out)

	// 28 days ending 3 days before the 26th, Google's current day.
	want := searchconsole.AnalyticsQuery{StartDate: recentStart, EndDate: recentEnd, Dimensions: []string{}, Filters: []searchconsole.Filter{}, Limit: defaultAnalyticsLimit + 1}
	if got := h.client.sentQueries(); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("queries = %+v, want %+v", got, want)
	}

	if out.Period != (DateRange{recentStart, recentEnd}) || out.NextCursor != "" ||
		!slices.Equal(out.Columns, []string{metricClicks, metricImpressions, metricCTR, metricPosition}) ||
		!reflect.DeepEqual(out.Rows, [][]any{{1.0, 10.0, 0.1, 3.0}}) {
		t.Errorf("output = %+v", out)
	}
}

func TestQueryAnalytics_MapsEveryArgument(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.ok(toolQueryAnalytics, map[string]any{
		argProperty: testDomain, argStartDate: testDay, argEndDate: testEnd,
		argDimensions: []string{dimQuery, dimAppearance},
		argFilters: []map[string]any{
			{argDimension: dimCountry, argValue: "FRA"},
			{argDimension: dimDevice, argOperator: "not_equals", argValue: "mobile"},
			{argDimension: dimQuery, argOperator: opRegex, argValue: "^Go"},
			{argDimension: dimPage, argOperator: "contains", argValue: "/Blog/"},
		},
		argSearchType: typeWeb, argDataState: dataStateAll, argAggregation: aggregationAuto, argLimit: 5,
	}, nil)

	want := searchconsole.AnalyticsQuery{
		StartDate: testDay, EndDate: testEnd, Dimensions: []string{dimQuery, "searchAppearance"},
		Filters: []searchconsole.Filter{
			{Dimension: "country", Operator: "equals", Expression: "fra"},
			{Dimension: "device", Operator: "notEquals", Expression: "MOBILE"},
			{Dimension: "query", Operator: "includingRegex", Expression: "^Go"},
			{Dimension: dimPage, Operator: "contains", Expression: "/Blog/"},
		},
		Type: typeWeb, DataState: "all", Aggregation: aggregationAuto, Limit: 6,
	}
	if got := h.client.sentQueries(); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("queries = %+v, want %+v", got, want)
	}
}

// TestQueryAnalytics_MapsGenerativeAI covers the arguments the test above
// cannot: Google refuses generative_ai with a query dimension.
func TestQueryAnalytics_MapsGenerativeAI(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.ok(toolQueryAnalytics, map[string]any{
		argProperty: testDomain, argDimensions: []string{dimPage, dimCountry}, argSearchType: typeWebMultimodal, argGenerativeAI: true,
	}, nil)

	got := h.client.sentQueries()[0]
	if got.Type != "webMultimodal" || got.Scope != "generativeAi" || !slices.Equal(got.Dimensions, []string{dimPage, dimCountry}) {
		t.Errorf("query = %+v, want webMultimodal, generativeAi, page and country", got)
	}
}

func TestQueryAnalytics_HourAndBranded(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.ok(toolQueryAnalytics, map[string]any{
		argProperty: testDomain, argDimensions: []string{dimHour},
		argFilters: []map[string]any{{argDimension: dimBranded, argValue: brandedNo}},
	}, nil)

	got := h.client.sentQueries()[0]
	if got.DataState != "hourly_all" || got.StartDate != "2026-12-25" || got.EndDate != "2026-12-26" {
		t.Errorf("hourly query = %+v, want hourly data of the last 2 days", got)
	}

	if want := (searchconsole.Filter{Dimension: "brandedClassification", Operator: "equals", Expression: "NON_BRANDED"}); got.Filters[0] != want {
		t.Errorf("filter = %+v, want %+v", got.Filters[0], want)
	}
}

// TestQueryAnalytics_NoPosition: Google measures no position for Discover, so
// the column is left out rather than filled with zeros.
func TestQueryAnalytics_NoPosition(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	var out AnalyticsOutput

	h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argSearchType: typeDiscover}, &out)

	if slices.Contains(out.Columns, metricPosition) || len(out.Rows[0]) != len(out.Columns) {
		t.Errorf("columns = %v, rows = %v", out.Columns, out.Rows)
	}
}

func TestQueryAnalytics_RefusesBadInput(t *testing.T) {
	t.Parallel()

	filter := func(dim, op, v string) []map[string]any {
		return []map[string]any{{argDimension: dim, argOperator: op, argValue: v}}
	}

	cases := map[string]struct {
		args map[string]any
		want string
	}{
		"property":           {map[string]any{argProperty: "example.com"}, "property must look like"},
		"prefix, no slash":   {map[string]any{argProperty: "https://example.com"}, "property must look like"},
		argDimension:         {map[string]any{argDimensions: []string{"city"}}, "dimensions must be"},
		"repeated dimension": {map[string]any{argDimensions: []string{dimQuery, dimQuery}}, "dimensions must be different"},
		"search type":        {map[string]any{argSearchType: "maps"}, "search_type must be one of"},
		argAggregation:       {map[string]any{argAggregation: googleAggregationByPage}, "aggregation must be one of"},
		"data state":         {map[string]any{argDataState: "fresh"}, "data_state must be"},
		"data state by hour": {map[string]any{argDimensions: []string{dimHour}, argDataState: "fresh"}, "data_state must be"},
		"final by hour":      {map[string]any{argDimensions: []string{dimHour}, argDataState: dataStateFinal}, "no final data"},
		"date":               {map[string]any{argStartDate: "12/01/2026"}, "start_date must be a day"},
		"end date":           {map[string]any{argEndDate: "yesterday"}, "end_date must be a day"},
		"dates reversed":     {map[string]any{argStartDate: "2026-12-05", argEndDate: testDay}, "must not be after"},
		"filter dimension":   {map[string]any{argFilters: filter(dimDate, opEquals, testDay)}, "filter days with start_date"},
		"filter operator":    {map[string]any{argFilters: filter(dimQuery, "like", "a")}, "operator must be one of"},
		"empty filter":       {map[string]any{argFilters: filter(dimQuery, opEquals, "")}, "value must hold"},
		"regex":              {map[string]any{argFilters: filter(dimQuery, opRegex, "a(?=b)")}, "RE2"},
		"branded operator":   {map[string]any{argFilters: filter(dimBranded, "contains", brandedYes)}, "branded filter takes"},
		"branded regex":      {map[string]any{argFilters: filter(dimBranded, opRegex, brandedYes)}, "branded filter takes"},
		"branded value":      {map[string]any{argFilters: filter(dimBranded, opEquals, "yes")}, "branded filter takes"},
		"branded with query": {map[string]any{argFilters: append(filter(dimBranded, opEquals, brandedYes), filter(dimQuery, opEquals, "a")...)}, "cannot be combined"},
		"property by page":   {map[string]any{argAggregation: aggregationProperty, argDimensions: []string{dimPage}}, "cannot be combined"},
		"property, discover": {map[string]any{argAggregation: aggregationProperty, argSearchType: typeDiscover}, "does not exist"},
		"generative ai":      {map[string]any{argGenerativeAI: true, argSearchType: "news"}, "generative_ai works with"},
		"ai, query dim":      {map[string]any{argGenerativeAI: true, argDimensions: []string{dimQuery}}, msgNoAIQuery},
		"ai, query filter":   {map[string]any{argGenerativeAI: true, argFilters: filter(dimQuery, opEquals, "a")}, msgNoAIQuery},
		"ai, appearance dim": {map[string]any{argGenerativeAI: true, argDimensions: []string{dimAppearance}}, msgNoAIQuery},
		"ai, appearance fil": {map[string]any{argGenerativeAI: true, argFilters: filter(dimAppearance, opEquals, "AMP_BLUE_LINK")}, msgNoAIQuery},
		"ai, branded dim":    {map[string]any{argGenerativeAI: true, argDimensions: []string{dimBranded}}, msgNoAIQuery},
		"ai, branded filter": {map[string]any{argGenerativeAI: true, argFilters: filter(dimBranded, opEquals, brandedYes)}, msgNoAIQuery},
		"discover, query":    {map[string]any{argSearchType: typeDiscover, argDimensions: []string{dimQuery}}, "search_type discover has no query data: use web, image, video or news"},
		"news app, filter":   {map[string]any{argSearchType: typeGoogleNews, argFilters: filter(dimQuery, opEquals, "a")}, "search_type google_news has no query data"},
		"multimodal, query":  {map[string]any{argSearchType: typeWebMultimodal, argDimensions: []string{dimQuery}}, "search_type web_multimodal has no query data"},
		"order":              {map[string]any{argOrderBy: "revenue"}, "order_by must be"},
		"ascending alone":    {map[string]any{argAscending: true}, "ascending needs order_by"},
		"ctr in percent":     {map[string]any{"max_ctr": 2}, "ratio"},
		"positions reversed": {map[string]any{argMinPosition: 20, argMaxPosition: 5}, argMaxPosition},
		"position, discover": {map[string]any{argMinPosition: 5, argSearchType: typeDiscover}, "no position"},
		"limit":              {map[string]any{argLimit: maxAnalyticsLimit + 1}, "limit must be"},
		"cursor":             {map[string]any{"cursor": "nope"}, "cursor is not valid"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)

			if _, ok := tc.args[argProperty]; !ok {
				tc.args[argProperty] = testDomain
			}

			res := h.call(toolQueryAnalytics, tc.args)
			if !res.IsError || !strings.Contains(resultText(res), tc.want) {
				t.Errorf("error = %q (isError %v), want %q", resultText(res), res.IsError, tc.want)
			}

			if n := h.client.callsOf(methodQuery); n != 0 {
				t.Errorf("Google calls = %d, want 0", n)
			}
		})
	}
}

// readAllRows follows next_cursor to the end and returns the first column.
func readAllRows(t *testing.T, h *harness, args map[string]any) (keys []string, pages int) {
	t.Helper()

	for {
		var out AnalyticsOutput

		h.ok(toolQueryAnalytics, args, &out)

		pages++

		for _, r := range out.Rows {
			keys = append(keys, fmt.Sprint(r[0]))
		}

		if out.NextCursor == "" {
			return keys, pages
		}

		if pages > 20 {
			t.Fatal("the cursor never ends")
		}

		args["cursor"] = out.NextCursor
	}
}

func TestQueryAnalytics_Pages(t *testing.T) {
	t.Parallel()

	rows := make([]searchconsole.AnalyticsRow, 0, 7)
	want := make([]string, 0, 7)

	for i := range 7 {
		want = append(want, fmt.Sprintf("q%d", i))
		rows = append(rows, row(float64(10-i), 100, 5, want[i]))
	}

	for name, extra := range map[string]map[string]any{
		"by Google": {},
		// Equal impressions on every row: only the tie-break keeps the pages apart.
		"by this server": {argOrderBy: metricImpressions},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.analytics = pagedRows(rows)

			args := map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}, argLimit: 3}
			maps.Copy(args, extra)

			if keys, pages := readAllRows(t, h, args); !slices.Equal(keys, want) || pages != 3 {
				t.Errorf("rows = %v in %d pages, want %v in 3", keys, pages, want)
			}
		})
	}
}

// TestQueryAnalytics_CursorPinsTheCall: a cursor keeps the days of the first
// page when the day changes, and is refused with other arguments.
func TestQueryAnalytics_CursorPinsTheCall(t *testing.T) {
	t.Parallel()

	now := testNow
	h := newHarness(t, func(d *Deps) { d.now = func() time.Time { return now } })
	h.client.analytics = pagedRows([]searchconsole.AnalyticsRow{row(2, 10, 1, "a"), row(1, 10, 1, "b")})

	args := map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}, argLimit: 1}

	var out AnalyticsOutput

	h.ok(toolQueryAnalytics, args, &out)

	first := out.Period
	now = now.AddDate(0, 0, 1)
	args["cursor"] = out.NextCursor

	h.ok(toolQueryAnalytics, args, &out)

	if out.Period != first {
		t.Errorf("second page covers %+v, want %+v", out.Period, first)
	}

	args[argDimensions] = []string{dimPage}
	h.fail(toolQueryAnalytics, args, "cursor is not valid: pass next_cursor of the previous answer unchanged, with the same other arguments")
}

func TestQueryAnalytics_SortsAndFiltersByMetric(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.analytics = pagedRows([]searchconsole.AnalyticsRow{
		row(50, 100, 1.2, "brand"),
		row(3, 900, 8, "generics"),
		row(2, 400, 12.5, "channels"),
		row(1, 5, 9, "rare"),
		row(0, 2000, 45, "far"),
	})

	var out AnalyticsOutput

	h.ok(toolQueryAnalytics, map[string]any{
		argProperty: testDomain, argDimensions: []string{dimQuery}, argOrderBy: metricImpressions,
		argMinImpressions: 100, "min_position": 5, "max_position": 20, "max_ctr": 0.05,
	}, &out)

	want := [][]any{{"generics", 3.0, 900.0, 0.0033, 8.0}, {"channels", 2.0, 400.0, 0.005, 12.5}}
	if !reflect.DeepEqual(out.Rows, want) {
		t.Errorf("rows = %v, want %v", out.Rows, want)
	}

	// The first page of a grouping by query also asks for the totals, in
	// parallel: find the rows request by its dimensions.
	if q, _ := queriesOf(t, h); q.Limit != searchconsole.MaxRows || q.Offset != 0 {
		t.Errorf("query = %+v, want every row Google gives", q)
	}

	h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}, argOrderBy: metricPosition, "ascending": true, argLimit: 2}, &out)

	if out.Rows[0][0] != "brand" || out.Rows[1][0] != "generics" {
		t.Errorf("best positions = %v", out.Rows)
	}
}

// TestAnalytics_SaysWhenRowsAreMissing: at Google's maximum, rows that this
// server could not see may rank first; the answer must say so.
func TestAnalytics_SaysWhenRowsAreMissing(t *testing.T) {
	t.Parallel()

	rows := make([]searchconsole.AnalyticsRow, searchconsole.MaxRows)
	for i := range rows {
		rows[i] = row(1, 10, 5, fmt.Sprintf("q%d", i))
	}

	h := newHarness(t)
	h.client.analytics = pagedRows(rows)

	var out AnalyticsOutput

	h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}, argOrderBy: metricPosition}, &out)

	if !slices.Equal(out.Notes, []string{noteTruncated}) {
		t.Errorf("notes = %v, want the truncation", out.Notes)
	}

	var cmpOut CompareOutput

	h.ok(toolCompareAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}, &cmpOut)

	if len(cmpOut.Notes) != 1 || !strings.HasPrefix(cmpOut.Notes[0], noteTruncated) {
		t.Errorf("compare notes = %v, want the truncation", cmpOut.Notes)
	}
}

// twoPeriods answers the recent period (from recentStart) and the earlier one.
func twoPeriods(recentStart string, now, before []searchconsole.AnalyticsRow) func(searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
	return func(q searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
		recent := q.StartDate == recentStart

		switch {
		case len(q.Dimensions) == 0 && recent:
			return searchconsole.AnalyticsResult{Rows: []searchconsole.AnalyticsRow{row(90, 1000, 6)}}
		case len(q.Dimensions) == 0:
			return searchconsole.AnalyticsResult{Rows: []searchconsole.AnalyticsRow{row(120, 1000, 5)}}
		case recent:
			return searchconsole.AnalyticsResult{Rows: slices.Clone(now)}
		}

		return searchconsole.AnalyticsResult{Rows: slices.Clone(before)}
	}
}

func TestCompareAnalytics(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.analytics = twoPeriods(recentStart,
		[]searchconsole.AnalyticsRow{row(10, 100, 7, queryFell), row(9, 50, 3, "new"), row(5, 100, 2, queryGrew)},
		[]searchconsole.AnalyticsRow{row(40, 200, 4, queryFell), row(2, 80, 6, queryGrew), row(1, 9, 9, "gone")})

	args := map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}

	var out CompareOutput

	h.ok(toolCompareAnalytics, args, &out)

	if out.EarlierPeriod != (DateRange{"2026-10-29", "2026-11-25"}) {
		t.Errorf("earlier period = %+v, want the 28 days just before", out.EarlierPeriod)
	}

	if out.Summary != "clicks 120 to 90 (-25%), impressions 1000 to 1000 (+0%); 4 of 4 rows" || out.Totals.Clicks != 90 || *out.EarlierTotals.Position != 5 {
		t.Errorf("totals = %q %+v %+v", out.Summary, out.Totals, out.EarlierTotals)
	}

	want := [][]any{
		{queryFell, 10.0, 40.0, -30.0, 100.0, 200.0, -100.0, 7.0, 4.0, 3.0},
		{"new", 9.0, 0.0, 9.0, 50.0, 0.0, 50.0, 3.0, nil, nil},
		{queryGrew, 5.0, 2.0, 3.0, 100.0, 80.0, 20.0, 2.0, 6.0, -4.0},
		{"gone", 0.0, 1.0, -1.0, 0.0, 9.0, -9.0, nil, 9.0, nil},
	}
	if !reflect.DeepEqual(out.Rows, want) || len(out.Columns) != len(want[0]) {
		t.Errorf("columns = %v, rows = %v, want %v", out.Columns, out.Rows, want)
	}

	firstColumn := func(extra map[string]any) []string {
		a := map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}
		maps.Copy(a, extra)

		var o CompareOutput

		h.ok(toolCompareAnalytics, a, &o)

		keys := []string{}
		for _, r := range o.Rows {
			keys = append(keys, fmt.Sprint(r[0]))
		}

		return keys
	}

	for name, tc := range map[string]struct {
		extra map[string]any
		want  []string
	}{
		"losses":           {map[string]any{argShow: showLosses}, []string{queryFell, "gone"}},
		"gains":            {map[string]any{argShow: showGains}, []string{"new", queryGrew}},
		"better positions": {map[string]any{argShow: showGains, argOrderBy: metricPosition}, []string{queryGrew}},
		"without noise":    {map[string]any{argMinImpressions: 60}, []string{queryFell, queryGrew}},
		"limit":            {map[string]any{argLimit: 1}, []string{queryFell}},
	} {
		if got := firstColumn(tc.extra); !slices.Equal(got, tc.want) {
			t.Errorf("%s: rows = %v, want %v", name, got, tc.want)
		}
	}
}

func TestCompareAnalytics_Periods(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	var out CompareOutput

	h.ok(toolCompareAnalytics, map[string]any{argProperty: testDomain, argCompareWith: compareWithYear}, &out)

	// 52 weeks earlier: the same weekdays.
	if out.EarlierPeriod != (DateRange{"2025-11-27", "2025-12-24"}) || out.Rows != nil {
		t.Errorf("previous year = %+v, rows %v", out.EarlierPeriod, out.Rows)
	}

	// Totals only: 2 requests, one row each.
	for _, q := range h.client.sentQueries() {
		if q.Limit != 1 || len(q.Dimensions) != 0 {
			t.Errorf("query = %+v, want totals", q)
		}
	}

	h.ok(toolCompareAnalytics, map[string]any{
		argProperty: testDomain, argStartDate: testDay, argEndDate: testEnd,
		"compare_start_date": testPastDay, "compare_end_date": "2026-11-03",
	}, &out)

	if out.EarlierPeriod != (DateRange{testPastDay, "2026-11-03"}) || len(out.Notes) != 1 {
		t.Errorf("custom period = %+v, notes %v; want a note on the lengths", out.EarlierPeriod, out.Notes)
	}

	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"date dimension": {map[string]any{argDimensions: []string{dimDate}}, "two periods share no day"},
		"both ways":      {map[string]any{argCompareWith: compareWithYear, "compare_start_date": testPastDay}, "not both"},
		"half a period":  {map[string]any{"compare_start_date": testPastDay}, "compare_end_date must be a day"},
		argCompareWith:   {map[string]any{argCompareWith: "last_year"}, "compare_with must be"},
		argShow:          {map[string]any{argShow: "winners"}, "show must be"},
		"order":          {map[string]any{argOrderBy: metricCTR}, "order_by must be"},
		"position":       {map[string]any{argOrderBy: metricPosition, argSearchType: typeDiscover}, "no position"},
	} {
		tc.args[argProperty] = testDomain

		if res := h.call(toolCompareAnalytics, tc.args); !res.IsError || !strings.Contains(resultText(res), tc.want) {
			t.Errorf("%s: error = %q, want %q", name, resultText(res), tc.want)
		}
	}

	h.client.setErr(methodQuery, searchconsole.ErrNoAccess)
	h.fail(toolCompareAnalytics, map[string]any{argProperty: testDomain}, msgNoAccess)
}

// TestCompareAnalytics_RefusesImpossibleCombinations: compare shares the checks
// of query_search_analytics, and Google's bare 400 never reaches the user.
func TestCompareAnalytics_RefusesImpossibleCombinations(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"ai, query dim": {map[string]any{argGenerativeAI: true, argDimensions: []string{dimQuery}}, msgNoAIQuery},
		"ai, query filter": {map[string]any{
			argGenerativeAI: true,
			argFilters:      []map[string]any{{argDimension: dimQuery, argValue: "a"}},
		}, msgNoAIQuery},
		"discover, query": {map[string]any{argSearchType: typeDiscover, argDimensions: []string{dimQuery}}, "search_type discover has no query data"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			tc.args[argProperty] = testDomain

			res := h.call(toolCompareAnalytics, tc.args)
			if !res.IsError || !strings.Contains(resultText(res), tc.want) {
				t.Errorf("error = %q (isError %v), want %q", resultText(res), res.IsError, tc.want)
			}

			if n := h.client.callsOf(methodQuery); n != 0 {
				t.Errorf("Google calls = %d, want 0", n)
			}
		})
	}
}

// TestQueryAnalytics_DatedRowsAreChronological: with date and another
// dimension Google sorts by clicks, but the schema promises oldest first.
func TestQueryAnalytics_DatedRowsAreChronological(t *testing.T) {
	t.Parallel()

	// In Google's order: clicks, then whatever. Two rows tie on date and clicks.
	byClicks := []searchconsole.AnalyticsRow{
		row(9, 100, 1, "2026-12-02", "mobile"),
		row(8, 100, 1, "2026-12-01", "mobile"),
		row(8, 90, 1, "2026-12-03", "desktop"),
		row(7, 50, 1, "2026-12-01", "tablet"),
		row(7, 80, 1, "2026-12-01", "desktop"),
		row(7, 80, 1, "2026-12-01", "bot"),
		row(1, 10, 1, "2026-12-02", "desktop"),
	}
	// Date first, then clicks, impressions, then the keys.
	want := []string{
		"2026-12-01 mobile", "2026-12-01 bot", "2026-12-01 desktop", "2026-12-01 tablet",
		"2026-12-02 mobile", "2026-12-02 desktop", "2026-12-03 desktop",
	}

	for name, tc := range map[string]struct {
		dims []string
		want []string
	}{
		"date first": {[]string{dimDate, dimDevice}, want},
		// The position of date among the dimensions does not matter.
		"date last": {[]string{dimDevice, dimDate}, []string{
			"mobile 2026-12-01", "bot 2026-12-01", "desktop 2026-12-01", "tablet 2026-12-01",
			"mobile 2026-12-02", "desktop 2026-12-02", "desktop 2026-12-03",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Rows reach this server with their keys in the order of the dimensions.
			rows := make([]searchconsole.AnalyticsRow, 0, len(byClicks))

			for _, r := range byClicks {
				r.Keys = slices.Clone(r.Keys)
				if tc.dims[0] == dimDevice {
					r.Keys[0], r.Keys[1] = r.Keys[1], r.Keys[0]
				}

				rows = append(rows, r)
			}

			h := newHarness(t)
			h.client.analytics = pagedRows(rows)

			// Each row must come out once, in order, across the pages of the cursor.
			var got []string

			args := map[string]any{argProperty: testDomain, argDimensions: tc.dims, argLimit: 3}

			for pages := 0; ; pages++ {
				var out AnalyticsOutput

				h.ok(toolQueryAnalytics, args, &out)

				for _, r := range out.Rows {
					got = append(got, fmt.Sprint(r[0], " ", r[1]))
				}

				if out.NextCursor == "" {
					break
				}

				if pages > 10 {
					t.Fatal("the cursor never ends")
				}

				args["cursor"] = out.NextCursor
			}

			if !slices.Equal(got, tc.want) {
				t.Errorf("rows = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestQueryAnalytics_DateAloneKeepsGoogleOrder: Google sorts these rows, so
// the server leaves them and pages through Google.
func TestQueryAnalytics_DateAloneKeepsGoogleOrder(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.analytics = pagedRows([]searchconsole.AnalyticsRow{row(1, 1, 1, "2026-12-01"), row(2, 1, 1, "2026-12-02")})

	h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimDate}, argLimit: 1}, nil)

	if got := h.client.sentQueries(); len(got) != 1 || got[0].Limit != 2 {
		t.Errorf("queries = %+v, want 1 paged request of 2 rows", got)
	}
}
