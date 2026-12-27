package tools

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

// Bounds of an analytics request.
const (
	// maxDimensions is one more than any useful grouping: each dimension
	// multiplies the rows, and Google returns at most 25,000.
	maxDimensions = 5
	maxFilters    = 10
	// maxExpressionLen is Google's own bound on a filter expression.
	maxExpressionLen = 4096
	// dateLayout is the day format of the Search Console API.
	dateLayout = time.DateOnly
)

// pacific is the fixed zone of Google's search days: its reference counts days
// at UTC-8, with no daylight saving time.
var pacific = time.FixedZone("PST", -8*60*60)

// Names of the values the tools take, each mapped to Google's own value: a
// name missing from its map is refused, so the maps are the validation too.
var (
	dimensionNames = map[string]string{
		dimQuery: "query", dimPage: "page", dimCountry: "country", dimDevice: "device", dimDate: "date",
		dimHour: "hour", dimAppearance: "searchAppearance", dimBranded: "brandedClassification",
	}
	operatorNames = map[string]string{
		opEquals: "equals", "not_equals": "notEquals", "contains": "contains", "not_contains": "notContains",
		opRegex: "includingRegex", opNotRegex: "excludingRegex",
	}
	searchTypeNames = map[string]string{
		typeWeb: "web", "image": "image", "video": "video", "news": "news", typeDiscover: "discover",
		typeGoogleNews: "googleNews", typeWebMultimodal: "webMultimodal",
	}
	aggregationNames = map[string]string{
		aggregationAuto: aggregationAuto, aggregationPage: googleAggregationByPage, aggregationProperty: "byProperty", "news_showcase_panel": "byNewsShowcasePanel",
	}
)

// Input values the rules below name.
const (
	dimQuery            = "query"
	dimPage             = "page"
	dimCountry          = "country"
	dimDevice           = "device"
	dimDate             = "date"
	dimHour             = "hour"
	dimAppearance       = "search_appearance"
	dimBranded          = "branded"
	opEquals            = "equals"
	opRegex             = "regex"
	opNotRegex          = "not_regex"
	typeWeb             = "web"
	typeDiscover        = "discover"
	typeGoogleNews      = "google_news"
	typeWebMultimodal   = "web_multimodal"
	aggregationAuto     = "auto"
	aggregationPage     = "page"
	aggregationProperty = "property"
	brandedYes          = "branded"
	brandedNo           = "non_branded"
)

// msgNoAIQueryData refuses generative_ai with the breakdowns Google lacks for it.
const msgNoAIQueryData = "generative_ai has no query, search_appearance or branded data: use page, country or device, or group by date"

// searchTypesWithoutQueries are the search types for which Google keeps no
// query data: asking for it fails with a bare 400.
var searchTypesWithoutQueries = []string{typeDiscover, typeGoogleNews, typeWebMultimodal}

// Google's values that no input name maps to.
const (
	googleScopeAI           = "generativeAi"
	googleAggregationByPage = "byPage"
	googleDataAll           = "all"
	googleDataHourly        = "hourly_all"
	googleBranded           = "BRANDED"
	googleNonBranded        = "NON_BRANDED"
	dataStateFinal          = "final"
	dataStateAll            = "all"
	defaultGoogleValue      = ""
)

// FilterInput keeps the rows whose dimension matches.
type FilterInput struct {
	Dimension string `json:"dimension" jsonschema:"query, page, country, device, search_appearance or branded"`
	Operator  string `json:"operator,omitempty" jsonschema:"equals (default), not_equals, contains, not_contains, regex or not_regex (RE2 syntax)"`
	Value     string `json:"value" jsonschema:"text to match: country is a 3-letter code (fra, usa), device is desktop, mobile or tablet, branded is branded or non_branded; for several countries or devices use operator regex, such as fra|usa"`
}

// analyticsSelection is what two analytics tools ask of Google in the same way.
type analyticsSelection struct {
	property, searchType, aggregation string
	generativeAI                      bool
	dimensions                        []string
	filters                           []FilterInput
}

// hasPosition reports whether Google measures a position for these results.
func (s analyticsSelection) hasPosition() bool {
	return !s.generativeAI && s.searchType != typeDiscover && s.searchType != typeGoogleNews
}

// query checks the selection and returns Google's request, without dates and
// limits.
func (s analyticsSelection) query() (searchconsole.AnalyticsQuery, error) {
	var q searchconsole.AnalyticsQuery

	if _, err := propertyID(s.property); err != nil {
		return q, err
	}

	var err error
	if q.Type, err = googleValue("search_type", searchTypeNames, s.searchType); err != nil {
		return q, err
	}

	if q.Aggregation, err = googleValue("aggregation", aggregationNames, s.aggregation); err != nil {
		return q, err
	}

	if s.generativeAI {
		if !slices.Contains([]string{"", typeWeb, typeWebMultimodal, typeDiscover}, s.searchType) {
			return q, newInputError("generative_ai works with search_type web, web_multimodal or discover only")
		}

		q.Scope = googleScopeAI
	}

	if q.Dimensions, err = googleDimensions(s.dimensions); err != nil {
		return q, err
	}

	if q.Filters, err = googleFilters(s.filters); err != nil {
		return q, err
	}

	return q, s.checkCombination()
}

// uses reports whether a dimension is grouped or filtered on.
func (s analyticsSelection) uses(dim string) bool {
	return slices.Contains(s.dimensions, dim) || s.usesFilter(dim)
}

// usesFilter reports whether a dimension is filtered on.
func (s analyticsSelection) usesFilter(dim string) bool {
	return slices.ContainsFunc(s.filters, func(f FilterInput) bool { return f.Dimension == dim })
}

// checkCombination refuses the combinations Google documents as impossible,
// or answers with a bare 400, with a better text than its "invalid argument".
func (s analyticsSelection) checkCombination() error {
	if err := s.checkAggregation(); err != nil {
		return err
	}

	if s.generativeAI && (s.uses(dimQuery) || s.uses(dimAppearance) || s.uses(dimBranded)) {
		return newInputError(msgNoAIQueryData)
	}

	if slices.Contains(s.dimensions, dimAppearance) && len(s.dimensions) > 1 {
		return newInputError("search_appearance must be the only dimension")
	}

	if slices.Contains(searchTypesWithoutQueries, s.searchType) && s.uses(dimQuery) {
		return newInputError(fmt.Sprintf("search_type %s has no query data: use web, image, video or news", s.searchType))
	}

	if s.usesFilter(dimBranded) && s.usesFilter(dimQuery) {
		return newInputError("a branded filter cannot be combined with a query filter: send two calls")
	}

	return nil
}

func (s analyticsSelection) checkAggregation() error {
	if s.aggregation != aggregationProperty {
		return nil
	}

	if s.uses(dimPage) {
		return newInputError("aggregation property cannot be combined with a page dimension or filter: leave aggregation out")
	}

	if s.searchType == typeDiscover || s.searchType == typeGoogleNews {
		return newInputError("aggregation property does not exist for discover and google_news: leave aggregation out")
	}

	return nil
}

// googleValue maps an input value to Google's, "" keeping Google's default.
func googleValue(field string, names map[string]string, v string) (string, error) {
	if v == "" {
		return defaultGoogleValue, nil
	}

	g, ok := names[v]
	if !ok {
		return "", newInputError(fmt.Sprintf("%s must be one of %s", field, strings.Join(slices.Sorted(maps.Keys(names)), ", ")))
	}

	return g, nil
}

func googleDimensions(dims []string) ([]string, error) {
	if len(dims) > maxDimensions {
		return nil, newInputError(fmt.Sprintf("dimensions must hold at most %d items, for example [%q, %q]", maxDimensions, dimQuery, dimPage))
	}

	out := make([]string, 0, len(dims))

	for i, d := range dims {
		g, ok := dimensionNames[d]
		if !ok || slices.Contains(dims[:i], d) {
			return nil, newInputError("dimensions must be different values of " + strings.Join(slices.Sorted(maps.Keys(dimensionNames)), ", "))
		}

		out = append(out, g)
	}

	return out, nil
}

func googleFilters(filters []FilterInput) ([]searchconsole.Filter, error) {
	if len(filters) > maxFilters {
		return nil, newInputError(fmt.Sprintf("filters must hold at most %d items", maxFilters))
	}

	out := make([]searchconsole.Filter, 0, len(filters))

	for i, f := range filters {
		g, err := googleFilter(f)
		if err != nil {
			return nil, newInputError(fmt.Sprintf("filter %d: %v", i, err))
		}

		out = append(out, g)
	}

	return out, nil
}

func googleFilter(f FilterInput) (searchconsole.Filter, error) {
	none := searchconsole.Filter{}

	switch f.Dimension {
	case dimQuery, dimPage, dimCountry, dimDevice, dimAppearance, dimBranded:
	default:
		return none, newInputError("dimension must be query, page, country, device, search_appearance or branded; " +
			"filter days with start_date and end_date")
	}

	operator := f.Operator
	if operator == "" {
		operator = opEquals
	}

	google, err := googleValue("operator", operatorNames, operator)
	if err != nil {
		return none, err
	}

	if f.Value == "" || len(f.Value) > maxExpressionLen {
		return none, newInputError(fmt.Sprintf("value must hold 1 to %d bytes", maxExpressionLen))
	}

	out := searchconsole.Filter{Dimension: dimensionNames[f.Dimension], Operator: google, Expression: f.Value}

	if operator == opRegex || operator == opNotRegex {
		// Google and Go both use RE2: refuse a bad expression with its reason
		// instead of Google's bare 400.
		if _, err := regexp.Compile(f.Value); err != nil {
			return none, newInputError("value is not a valid RE2 regular expression (no lookaround, no backreference)")
		}

		if f.Dimension != dimBranded {
			return out, nil
		}
	}

	switch f.Dimension {
	case dimCountry:
		out.Expression = strings.ToLower(f.Value)
	case dimDevice, dimAppearance:
		out.Expression = strings.ToUpper(f.Value)
	case dimBranded:
		return brandedFilter(out, operator, f.Value)
	}

	return out, nil
}

func brandedFilter(out searchconsole.Filter, operator, v string) (searchconsole.Filter, error) {
	switch {
	case operator != opEquals:
	case v == brandedYes:
		out.Expression = googleBranded

		return out, nil
	case v == brandedNo:
		out.Expression = googleNonBranded

		return out, nil
	}

	return searchconsole.Filter{}, newInputError(fmt.Sprintf("a branded filter takes operator equals and value %s or %s", brandedYes, brandedNo))
}

// dateRange is an inclusive range of days.
type dateRange struct{ start, end time.Time }

func (r dateRange) days() int { return int(r.end.Sub(r.start).Hours()/hoursPerDay) + 1 }

func (r dateRange) shift(days int) dateRange {
	return dateRange{r.start.AddDate(0, 0, days), r.end.AddDate(0, 0, days)}
}

func (r dateRange) output() DateRange {
	return DateRange{StartDate: r.start.Format(dateLayout), EndDate: r.end.Format(dateLayout)}
}

const hoursPerDay = 24

// DateRange is the days an answer covers.
type DateRange struct {
	StartDate string `json:"start_date" jsonschema:"first day, Pacific time"`
	EndDate   string `json:"end_date" jsonschema:"last day included, Pacific time"`
}

// parseRange reads two day arguments; both are needed, in order.
func parseRange(startField, start, endField, end string) (dateRange, error) {
	s, err := time.Parse(dateLayout, start)
	if err != nil {
		return dateRange{}, newInputError(fmt.Sprintf("%s must be a day such as %q", startField, dateExample))
	}

	e, err := time.Parse(dateLayout, end)
	if err != nil {
		return dateRange{}, newInputError(fmt.Sprintf("%s must be a day such as %q", endField, dateExample))
	}

	if e.Before(s) {
		return dateRange{}, newInputError(fmt.Sprintf("%s must not be after %s", startField, endField))
	}

	return dateRange{s, e}, nil
}

// today is the current day of Google's search data, at midnight UTC like the
// days time.Parse returns.
func (t toolset) today() time.Time {
	now := time.Now
	if t.deps.now != nil {
		now = t.deps.now
	}

	y, m, d := now().In(pacific).Date()

	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// rangeOrDefault is the asked range, or a range of `days` days ending lag days ago.
// One date alone is completed: start_date to the last day, or as many days
// up to end_date.
func (t toolset) rangeOrDefault(start, end string, days, lag int) (dateRange, error) {
	last := t.today().AddDate(0, 0, -lag)

	if end == "" {
		end = last.Format(dateLayout)
	}

	if start == "" {
		e, err := time.Parse(dateLayout, end)
		if err != nil {
			return dateRange{}, newInputError(fmt.Sprintf("end_date must be a day such as %q", dateExample))
		}

		start = e.AddDate(0, 0, 1-days).Format(dateLayout)
	}

	return parseRange("start_date", start, "end_date", end)
}
