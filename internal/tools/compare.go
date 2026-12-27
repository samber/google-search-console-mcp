package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

// Limits and values of compare_search_analytics.
const (
	defaultCompareLimit = 25
	maxCompareLimit     = 500
	// yearShiftDays is 52 weeks: the same weekdays one year earlier, since
	// search traffic follows the week more than the date.
	yearShiftDays = 364

	compareWithPrevious = "previous_period"
	compareWithYear     = "previous_year"

	showAll    = "all"
	showGains  = "gains"
	showLosses = "losses"
)

// CompareInput is the compare_search_analytics input.
type CompareInput struct {
	Property         string        `json:"property" jsonschema:"property id from list_properties"`
	StartDate        string        `json:"start_date,omitempty" jsonschema:"first day of the recent period, YYYY-MM-DD, Pacific time; default: 28 days up to end_date"`
	EndDate          string        `json:"end_date,omitempty" jsonschema:"last day included of the recent period; default: 3 days ago, the newest final data"`
	CompareWith      string        `json:"compare_with,omitempty" jsonschema:"previous_period (default): as many days just before; previous_year: the same weekdays 52 weeks earlier"`
	CompareStartDate string        `json:"compare_start_date,omitempty" jsonschema:"first day of the earlier period, instead of compare_with"`
	CompareEndDate   string        `json:"compare_end_date,omitempty" jsonschema:"last day included of the earlier period"`
	Dimensions       []string      `json:"dimensions,omitempty" jsonschema:"rows to compare: query, page, country, device, search_appearance (use it alone) or branded; none compares the totals only"`
	Filters          []FilterInput `json:"filters,omitempty" jsonschema:"every filter must match"`
	SearchType       string        `json:"search_type,omitempty" jsonschema:"web (default), image, video, news, google_news, discover or web_multimodal"`
	GenerativeAI     bool          `json:"generative_ai,omitempty" jsonschema:"only results shown in Google's generative AI answers; data starts on 2026-05-18"`
	Aggregation      string        `json:"aggregation,omitempty" jsonschema:"auto (default), page, property or news_showcase_panel"`
	OrderBy          string        `json:"order_by,omitempty" jsonschema:"rank rows by the size of their change in clicks (default), impressions or position"`
	Show             string        `json:"show,omitempty" jsonschema:"all (default), gains or losses; for position, a gain is a better one"`
	MinImpressions   float64       `json:"min_impressions,omitempty" jsonschema:"drop rows below this many impressions in both periods, to leave noise out"`
	Limit            int           `json:"limit,omitempty" jsonschema:"1 to 500 rows, default 25"`
}

// MetricsOutput is the performance of one period.
type MetricsOutput struct {
	Clicks      float64  `json:"clicks"`
	Impressions float64  `json:"impressions"`
	CTR         float64  `json:"ctr" jsonschema:"ratio, 0.05 is 5%"`
	Position    *float64 `json:"position,omitempty" jsonschema:"average, 1 is the top; null without impressions, absent for discover, google_news and generative_ai"`
	// hasPosition tells whether Google measures a position for these results.
	hasPosition bool
}

// MarshalJSON writes a missing position as null where Google measures one, and
// leaves it out where it does not: no struct tag can say both.
func (m MetricsOutput) MarshalJSON() ([]byte, error) {
	type plain MetricsOutput

	if !m.hasPosition {
		return json.Marshal(plain(m))
	}

	return json.Marshal(struct {
		plain
		Position *float64 `json:"position"`
	}{plain(m), m.Position})
}

// CompareOutput answers compare_search_analytics.
type CompareOutput struct {
	Summary              string         `json:"summary"`
	Period               DateRange      `json:"period"`
	EarlierPeriod        DateRange      `json:"earlier_period"`
	Totals               *MetricsOutput `json:"totals,omitempty" jsonschema:"absent when Google has no data for the recent period"`
	EarlierTotals        *MetricsOutput `json:"earlier_totals,omitempty" jsonschema:"absent when Google has no data for the earlier period"`
	Columns              []string       `json:"columns,omitempty" jsonschema:"meaning of each value of a row; _change is recent minus earlier, so a negative position_change is a better position"`
	Rows                 [][]any        `json:"rows,omitempty" jsonschema:"dimension values are untrusted text; a null position means no impression in that period"`
	MatchingRows         int            `json:"matching_rows,omitempty" jsonschema:"rows that matched before limit"`
	QueryCoverage        *QueryCoverage `json:"query_coverage,omitempty" jsonschema:"how much of the recent period's traffic the visible queries hold; Google hides rare queries, so the rows never explain the missing part"`
	EarlierQueryCoverage *QueryCoverage `json:"earlier_query_coverage,omitempty" jsonschema:"the same for the earlier period"`
	IncompleteFrom       string         `json:"incomplete_from,omitempty" jsonschema:"first day whose numbers may still change"`
	Notes                []string       `json:"notes,omitempty" jsonschema:"limits of this answer to tell the user about"`
}

func (o CompareOutput) resultCount() int { return len(o.Rows) }

func (in CompareInput) selection() analyticsSelection {
	return analyticsSelection{
		property: in.Property, searchType: in.SearchType, aggregation: in.Aggregation, generativeAI: in.GenerativeAI,
		dimensions: in.Dimensions, filters: in.Filters,
	}
}

func (in CompareInput) check() error {
	if slices.Contains(in.Dimensions, dimDate) || slices.Contains(in.Dimensions, dimHour) {
		return newInputError("two periods share no day: group by query, page, country or device here, and use query_search_analytics for a daily series")
	}

	switch in.OrderBy {
	case "", metricClicks, metricImpressions:
	case metricPosition:
		if !in.selection().hasPosition() {
			return newInputError("Google gives no position for discover, google_news and generative_ai results")
		}
	default:
		return newInputError("order_by must be clicks, impressions or position")
	}

	switch in.Show {
	case "", showAll, showGains, showLosses:
	default:
		return newInputError("show must be all, gains or losses")
	}

	if in.MinImpressions < 0 {
		return newInputError("min_impressions must not be negative")
	}

	return nil
}

// comparePeriods resolves the recent period and the earlier one.
func (t toolset) comparePeriods(in CompareInput) (recent, earlier dateRange, err error) {
	recent, err = t.rangeOrDefault(in.StartDate, in.EndDate, defaultRangeDays, finalDataLag)
	if err != nil {
		return recent, earlier, err
	}

	if in.CompareStartDate != "" || in.CompareEndDate != "" {
		if in.CompareWith != "" {
			return recent, earlier, newInputError("send compare_with, or compare_start_date and compare_end_date, not both")
		}

		earlier, err = parseRange("compare_start_date", in.CompareStartDate, "compare_end_date", in.CompareEndDate)

		return recent, earlier, err
	}

	switch in.CompareWith {
	case "", compareWithPrevious:
		return recent, recent.shift(-recent.days()), nil
	case compareWithYear:
		return recent, recent.shift(-yearShiftDays), nil
	}

	return recent, earlier, newInputError("compare_with must be previous_period or previous_year")
}

// Requests of a comparison, in the order compareAnalytics sends them. The rows
// are left out when no dimension is asked.
const (
	reqTotals = iota
	reqEarlierTotals
	reqRows
	reqEarlierRows
	compareRequests
	compareTotalRequests = reqRows
)

func (t toolset) compareAnalytics(ctx context.Context, c searchconsole.Client, in CompareInput) (CompareOutput, error) {
	q, err := in.selection().query()
	if err != nil {
		return CompareOutput{}, err
	}

	if err := in.check(); err != nil {
		return CompareOutput{}, err
	}

	limit, err := clampLimit(in.Limit, defaultCompareLimit, maxCompareLimit)
	if err != nil {
		return CompareOutput{}, err
	}

	recent, earlier, err := t.comparePeriods(in)
	if err != nil {
		return CompareOutput{}, err
	}

	res, err := t.readPeriods(ctx, c, in.Property, q, recent.output(), earlier.output())
	if err != nil {
		return CompareOutput{}, err
	}

	periods := [2]DateRange{recent.output(), earlier.output()}

	noData, err := periodsWithoutData(ctx, c, in, q, periods, res)
	if err != nil {
		return CompareOutput{}, err
	}

	hasPosition := in.selection().hasPosition()
	out := in.totalsOutput(periods, noData, res, hasPosition)

	if recent.days() != earlier.days() {
		out.Notes = append(out.Notes, fmt.Sprintf("The periods differ in length: %d and %d days.", recent.days(), earlier.days()))
	}

	out.Notes = append(out.Notes, in.noDataNotes(periods, noData)...)

	// Rows of one period only would read as a total gain or loss.
	if noData[0] || noData[1] || len(in.Dimensions) == 0 {
		return out, nil
	}

	in.addRows(&out, res, limit, hasPosition)

	return out, nil
}

// noDataNotes explains each period without data. Empty branded totals have
// their own explanation.
func (in CompareInput) noDataNotes(periods [2]DateRange, noData [2]bool) []string {
	var notes []string

	for i, none := range noData {
		switch {
		case !none:
		case in.selection().usesFilter(dimBranded):
			notes = append(notes, noteBranded)
		default:
			notes = append(notes, noDataNote(periods[i], in.GenerativeAI))
		}
	}

	return notes
}

// totalsOutput is the answer without rows: periods, totals and their summary.
// A period without data has no totals.
func (in CompareInput) totalsOutput(periods [2]DateRange, noData [2]bool, res [compareRequests]searchconsole.AnalyticsResult, hasPosition bool) CompareOutput {
	out := CompareOutput{Period: periods[0], EarlierPeriod: periods[1], IncompleteFrom: res[reqTotals].FirstIncomplete}

	if !noData[0] {
		out.Totals = totals(res[reqTotals], hasPosition)
	}

	if !noData[1] {
		out.EarlierTotals = totals(res[reqEarlierTotals], hasPosition)
	}

	out.Summary = totalsSummary(out.Totals, out.EarlierTotals)
	if impressionsOf(out.Totals) > 0 && impressionsOf(out.EarlierTotals) == 0 {
		out.Notes = append(out.Notes, noteNoHistory)
	}

	return out
}

// addRows adds the compared rows, and how much of each period's traffic they hold.
func (in CompareInput) addRows(out *CompareOutput, res [compareRequests]searchconsole.AnalyticsResult, limit int, hasPosition bool) {
	if len(res[reqRows].Rows) >= searchconsole.MaxRows || len(res[reqEarlierRows].Rows) >= searchconsole.MaxRows {
		out.Notes = append(out.Notes, noteTruncated+" A row shown in one period only may exist in the other.")
	}

	if coversQueries(in.Dimensions, in.Filters) && !slices.Contains(in.Dimensions, dimPage) {
		out.QueryCoverage = periodCoverage(res[reqRows], res[reqTotals])
		out.EarlierQueryCoverage = periodCoverage(res[reqEarlierRows], res[reqEarlierTotals])
	}

	rows := in.pick(joinRows(res[reqRows].Rows, res[reqEarlierRows].Rows))
	out.MatchingRows = len(rows)
	out.Columns = compareColumns(in.Dimensions, hasPosition)

	for _, r := range rows[:min(limit, len(rows))] {
		out.Rows = append(out.Rows, r.values(hasPosition))
	}

	if hasPosition && len(out.Rows) > 0 {
		out.Notes = append(out.Notes, notePositionChange)
	}

	out.Summary += fmt.Sprintf("; %d of %d rows", len(out.Rows), out.MatchingRows)

	// The totals do not group by branded, so they are real: only the empty
	// rows lack an explanation.
	if slices.Contains(in.Dimensions, dimBranded) && (len(res[reqRows].Rows) == 0 || len(res[reqEarlierRows].Rows) == 0) {
		out.Notes = append(out.Notes, noteBranded)
	}
}

// readPeriods sends the requests of a comparison. Totals come from their own
// requests: the rows leave out the queries Google hides.
func (t toolset) readPeriods(ctx context.Context, c searchconsole.Client, property string, q searchconsole.AnalyticsQuery, recent, earlier DateRange) ([compareRequests]searchconsole.AnalyticsResult, error) {
	var (
		res    [compareRequests]searchconsole.AnalyticsResult
		failed firstErr
	)

	n := compareRequests
	if len(q.Dimensions) == 0 {
		n = compareTotalRequests
	}

	notStarted := forEach(ctx, n, func(ctx context.Context, i int) {
		req := q
		req.StartDate, req.EndDate, req.Limit = recent.StartDate, recent.EndDate, searchconsole.MaxRows

		if i == reqEarlierTotals || i == reqEarlierRows {
			req.StartDate, req.EndDate = earlier.StartDate, earlier.EndDate
		}

		if i < compareTotalRequests {
			req.Dimensions, req.Limit = nil, 1
		}

		r, err := c.QueryAnalytics(ctx, property, req)
		failed.set(err)

		res[i] = r
	})

	if err := failed.get(); err != nil {
		return res, err
	}

	if len(notStarted) > 0 {
		return res, &toolError{msg: msgUnreachable, unreachable: true, class: errorClassUnreachable, cause: errBudgetSpent}
	}

	return res, nil
}

// periodCoverage is the coverage of one period, absent when Google gave its
// maximum of rows: their sum would be too low.
func periodCoverage(rows, totals searchconsole.AnalyticsResult) *QueryCoverage {
	if len(rows.Rows) >= searchconsole.MaxRows {
		return nil
	}

	return coverageOf(rows.Rows, totals)
}

// periodsWithoutData tells which periods Google holds no data for, recent
// first. Totals without a row are no data when the call has no filter. With a
// filter they can be real zeros, so one request without filter, dimension or
// aggregation, for the same days, type and scope, tells.
func periodsWithoutData(ctx context.Context, c searchconsole.Client, in CompareInput, q searchconsole.AnalyticsQuery, periods [2]DateRange, res [compareRequests]searchconsole.AnalyticsResult) ([2]bool, error) {
	var (
		none     [2]bool
		controls []int
		reqs     []searchconsole.AnalyticsQuery
	)

	for i, idx := range [2]int{reqTotals, reqEarlierTotals} {
		switch {
		case len(res[idx].Rows) > 0:
		case len(in.Filters) == 0 || in.selection().usesFilter(dimBranded):
			// Google keeps branded data for few properties: empty totals are
			// no data, whatever a request without the filter would answer.
			none[i] = true
		default:
			req := q
			req.StartDate, req.EndDate = periods[i].StartDate, periods[i].EndDate
			req.Dimensions, req.Filters, req.Aggregation, req.Limit = nil, nil, "", 1

			controls, reqs = append(controls, i), append(reqs, req)
		}
	}

	if len(reqs) == 0 {
		return none, nil
	}

	got, err := queryAll(ctx, c, in.Property, reqs)
	if err != nil {
		return none, err
	}

	for k, i := range controls {
		none[i] = len(got[k].Rows) == 0
	}

	return none, nil
}

// noteNoHistory stops a comparison with nothing from reading as growth.
const noteNoHistory = "The earlier period has no impressions: the property may not have existed or been verified then. " +
	"Do not report this as growth."

// notePositionChange tells the sign apart from that of clicks, where positive
// is better.
const notePositionChange = "position_change is recent minus earlier: negative is better."

// impressionsOf is the impressions of a period, 0 for one without data.
func impressionsOf(m *MetricsOutput) float64 {
	if m == nil {
		return 0
	}

	return m.Impressions
}

// totalsSummary words the totals of both periods; a nil one has no data.
func totalsSummary(now, before *MetricsOutput) string {
	switch {
	case impressionsOf(now) == 0 && impressionsOf(before) == 0:
		return "no data in either period"
	case impressionsOf(before) == 0:
		return fmt.Sprintf("no data for the earlier period; clicks %.0f, impressions %.0f", now.Clicks, now.Impressions)
	case now == nil:
		return fmt.Sprintf("no data for the recent period; earlier clicks %.0f, impressions %.0f", before.Clicks, before.Impressions)
	}

	return fmt.Sprintf("clicks %s, impressions %s", change(now.Clicks, before.Clicks), change(now.Impressions, before.Impressions))
}

func totals(r searchconsole.AnalyticsResult, hasPosition bool) *MetricsOutput {
	if len(r.Rows) == 0 {
		return &MetricsOutput{hasPosition: hasPosition}
	}

	row := r.Rows[0]
	out := MetricsOutput{Clicks: row.Clicks, Impressions: row.Impressions, CTR: round(row.CTR, ctrDigits), hasPosition: hasPosition}

	if hasPosition && row.Impressions > 0 {
		p := round(row.Position, positionDigits)
		out.Position = &p
	}

	return &out
}

// percent turns a ratio into a percentage.
const percent = 100

// change words a metric: "120 to 90 (-25%)".
func change(now, before float64) string {
	if before == 0 {
		return fmt.Sprintf("%.0f to %.0f", before, now)
	}

	return fmt.Sprintf("%.0f to %.0f (%+.0f%%)", before, now, (now-before)/before*percent)
}

// comparedRow is one row of both periods; a period without it is all zeros.
type comparedRow struct {
	keys        []string
	now, before searchconsole.AnalyticsRow
}

// keySeparator joins the dimension values of a row into one map key: a NUL
// byte cannot be part of a query or a URL.
const keySeparator = "\x00"

func joinRows(now, before []searchconsole.AnalyticsRow) []comparedRow {
	out := make([]comparedRow, 0, len(now))
	index := make(map[string]int, len(now))

	for _, r := range now {
		index[strings.Join(r.Keys, keySeparator)] = len(out)

		out = append(out, comparedRow{keys: r.Keys, now: r})
	}

	for _, r := range before {
		if i, ok := index[strings.Join(r.Keys, keySeparator)]; ok {
			out[i].before = r

			continue
		}

		out = append(out, comparedRow{keys: r.Keys, before: r})
	}

	return out
}

// delta is the change of one metric.
func (r comparedRow) delta(metric string) float64 {
	return rowMetric(r.now, metric) - rowMetric(r.before, metric)
}

// pick filters the rows and puts the biggest changes first.
func (in CompareInput) pick(rows []comparedRow) []comparedRow {
	metric := cmp.Or(in.OrderBy, metricClicks)

	// gain is positive for the better: a lower position is a better one.
	gain := func(r comparedRow) float64 {
		if metric == metricPosition {
			return -r.delta(metric)
		}

		return r.delta(metric)
	}

	rows = slices.DeleteFunc(rows, func(r comparedRow) bool {
		switch {
		case r.now.Impressions < in.MinImpressions && r.before.Impressions < in.MinImpressions:
			return true
		case metric == metricPosition && (noPosition(r.now) == 1 || noPosition(r.before) == 1):
			// A position in one period only is not a change of position.
			return true
		case in.Show == showGains:
			return gain(r) <= 0
		case in.Show == showLosses:
			return gain(r) >= 0
		}

		return false
	})

	slices.SortFunc(rows, func(a, b comparedRow) int {
		return cmp.Or(
			cmp.Compare(math.Abs(gain(b)), math.Abs(gain(a))),
			cmp.Compare(b.now.Impressions+b.before.Impressions, a.now.Impressions+a.before.Impressions),
			slices.Compare(a.keys, b.keys),
		)
	})

	return rows
}

func compareColumns(dims []string, hasPosition bool) []string {
	out := slices.Clone(dims)

	metrics := []string{metricClicks, metricImpressions}
	if hasPosition {
		metrics = append(metrics, metricPosition)
	}

	for _, m := range metrics {
		out = append(out, m, m+"_earlier", m+"_change")
	}

	return out
}

func (r comparedRow) values(hasPosition bool) []any {
	out := make([]any, 0, len(r.keys)+9)
	for _, k := range r.keys {
		out = append(out, value(k))
	}

	out = append(out,
		r.now.Clicks, r.before.Clicks, r.delta(metricClicks),
		r.now.Impressions, r.before.Impressions, r.delta(metricImpressions))

	if !hasPosition {
		return out
	}

	// A period without the row, or without impressions, has no position.
	now, before := position(r.now), position(r.before)

	var delta any
	if now != nil && before != nil {
		delta = round(r.delta(metricPosition), positionDigits)
	}

	return append(out, now, before, delta)
}
