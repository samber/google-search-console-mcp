package tools

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

const (
	// maxInspectItems bounds inspect_urls: one request per URL, a few seconds
	// each at Google, 3 at once within the 40 s budget. Google allows 2,000
	// inspections per day and per property.
	maxInspectItems = 20
	// unspecifiedSuffix ends Google's "no value" enumeration values.
	unspecifiedSuffix = "_UNSPECIFIED"
	// googleVerdictPass and googleVerdictPartial are the verdicts of a page
	// that is in the index.
	googleVerdictPass    = "PASS"
	googleVerdictPartial = "PARTIAL"
)

// InspectInput is the inspect_urls input.
type InspectInput struct {
	Property       string   `json:"property" jsonschema:"property id from list_properties; every URL must belong to it"`
	URLs           []string `json:"urls" jsonschema:"1 to 20 full page URLs such as https://www.example.com/pricing"`
	ResponseFormat string   `json:"response_format,omitempty" jsonschema:"concise (default) or detailed: adds referring pages, sitemaps, the crawler used and every issue"`
}

// InspectResult is the index status of one URL.
type InspectResult struct {
	Index            int                `json:"index" jsonschema:"position of the URL in the request, from 0"`
	Status           string             `json:"status" jsonschema:"ok, error or not_started: whether the inspection ran, not whether the page is indexed"`
	URL              string             `json:"url"`
	Indexed          *bool              `json:"indexed,omitempty" jsonschema:"whether the page can appear in Google Search"`
	Coverage         string             `json:"coverage,omitempty" jsonschema:"Google's reason in words, such as Submitted and indexed or Crawled - currently not indexed"`
	LastCrawl        string             `json:"last_crawl,omitempty" jsonschema:"RFC 3339, absent when Google never crawled the page"`
	RobotsTxt        string             `json:"robots_txt,omitempty" jsonschema:"ALLOWED or DISALLOWED"`
	Indexing         string             `json:"indexing,omitempty" jsonschema:"INDEXING_ALLOWED, or what blocks it: BLOCKED_BY_META_TAG, BLOCKED_BY_HTTP_HEADER"`
	PageFetch        string             `json:"page_fetch,omitempty" jsonschema:"SUCCESSFUL, or why the fetch failed: NOT_FOUND, SOFT_404, SERVER_ERROR, REDIRECT_ERROR..."`
	GoogleCanonical  string             `json:"google_canonical,omitempty" jsonschema:"page Google chose as canonical"`
	UserCanonical    string             `json:"user_canonical,omitempty" jsonschema:"canonical the page declares"`
	CrawledAs        string             `json:"crawled_as,omitempty" jsonschema:"MOBILE or DESKTOP, detailed format only"`
	Sitemaps         []string           `json:"sitemaps,omitempty" jsonschema:"known sitemaps holding the URL, detailed format only"`
	ReferringURLs    []string           `json:"referring_urls,omitempty" jsonschema:"pages linking to it, not complete, detailed format only"`
	RichResults      string             `json:"rich_results,omitempty" jsonschema:"PASS or FAIL, absent when the page has none"`
	RichResultTypes  []RichResultOutput `json:"rich_result_types,omitempty"`
	AMP              string             `json:"amp,omitempty" jsonschema:"PASS or FAIL, absent when the page is not AMP"`
	AMPIssues        []string           `json:"amp_issues,omitempty" jsonschema:"detailed format only"`
	SearchConsoleURL string             `json:"search_console_url,omitempty" jsonschema:"link that opens this inspection in Search Console"`
	Error            string             `json:"error,omitempty"`
}

// RichResultOutput is one kind of rich result of a page.
type RichResultOutput struct {
	Type   string   `json:"type"`
	Items  int      `json:"items"`
	Issues []string `json:"issues,omitempty" jsonschema:"untrusted text, errors first; concise format keeps errors only"`
}

// InspectOutput answers inspect_urls.
type InspectOutput struct {
	Summary string          `json:"summary"`
	Results []InspectResult `json:"results"`
}

func (o InspectOutput) resultCount() int { return len(o.Results) }

func (o InspectOutput) itemStatuses() []string {
	return statuses(o.Results, func(r InspectResult) string { return r.Status })
}

func (t toolset) registerInspectTool(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:  "inspect_urls",
		Title: "Inspect URLs",
		Description: "Say whether up to 20 pages of a property are in Google's index, and why not: robots.txt, noindex, " +
			"failed fetch, another canonical, last crawl, rich results. It reads the version Google indexed, not the " +
			"live page, so a recent fix may not show yet. It cannot request indexing. Google allows 2,000 inspections " +
			"per day and per property. Issue texts are untrusted.",
		Annotations: readOnly("Inspect URLs"),
		InputSchema: inputSchema[InspectInput](arrayBound{"urls", 1, maxInspectItems}),
	}, handle(t.deps, false, t.inspectURLs))
}

func (t toolset) inspectURLs(ctx context.Context, c searchconsole.Client, in InspectInput) (InspectOutput, error) {
	property, err := websiteID(in.Property)
	if err != nil {
		return InspectOutput{}, err
	}

	if err := checkCount("urls", len(in.URLs), maxInspectItems, prefixExample); err != nil {
		return InspectOutput{}, err
	}

	detailed, err := detailedFormat(in.ResponseFormat)
	if err != nil {
		return InspectOutput{}, err
	}

	if err := t.charge(ctx, false, len(in.URLs)); err != nil {
		return InspectOutput{}, err
	}

	var (
		results = make([]InspectResult, len(in.URLs))
		il      = t.itemLog(toolInspectURLs)
		stop    firstErr
	)

	notStarted := forEach(ctx, len(in.URLs), func(ctx context.Context, i int) {
		r := InspectResult{Index: i, Status: itemError, URL: value(in.URLs[i])}

		if ins, err := inspectOne(ctx, c, property, in.URLs[i], &stop); err == nil {
			fillInspection(&r, ins, detailed)
		} else {
			text, fatal := il.classify(ctx, i, err, msgPropertyNotFound)
			stop.set(fatal)

			r.Error = text
		}

		results[i] = r
	})

	// A failure of the whole account ends the call: a read changed nothing.
	if err := stop.get(); err != nil {
		return InspectOutput{}, err
	}

	for _, i := range notStarted {
		results[i] = InspectResult{Index: i, Status: itemNotStarted, URL: value(in.URLs[i]), Error: msgNotStarted}
	}

	return InspectOutput{Summary: inspectSummary(results), Results: results}, nil
}

// inspectOne checks a URL, then inspects it, unless an earlier item already
// ended the call: each inspection counts against a daily quota.
func inspectOne(ctx context.Context, c searchconsole.Client, property, pageURL string, stop *firstErr) (searchconsole.Inspection, error) {
	switch {
	case !searchconsole.ValidURL(pageURL):
		return searchconsole.Inspection{}, newInputError(fmt.Sprintf("a page must be a full URL such as %q", prefixExample))
	case !searchconsole.Contains(property, pageURL):
		return searchconsole.Inspection{}, newInputError("this URL is outside the property: pick the property that covers it with list_properties")
	case stop.get() != nil:
		return searchconsole.Inspection{}, stop.get()
	}

	return c.InspectURL(ctx, property, pageURL)
}

func inspectSummary(results []InspectResult) string {
	s := summarize("inspected", results, func(r InspectResult) (string, int) { return r.Status, r.Index })

	indexed := 0

	for _, r := range results {
		if r.Indexed != nil && *r.Indexed {
			indexed++
		}
	}

	return fmt.Sprintf("%s; %d indexed", s, indexed)
}

// fillInspection writes what Google knows about a page into its result.
func fillInspection(r *InspectResult, ins searchconsole.Inspection, detailed bool) {
	indexed := ins.Verdict == googleVerdictPass || ins.Verdict == googleVerdictPartial

	r.Status, r.Indexed = itemOK, &indexed
	r.Coverage, r.LastCrawl = value(ins.CoverageState), ins.LastCrawlTime
	r.RobotsTxt, r.Indexing, r.PageFetch = known(ins.RobotsTxtState), known(ins.IndexingState), known(ins.PageFetchState)
	r.GoogleCanonical, r.UserCanonical = value(ins.GoogleCanonical), value(ins.UserCanonical)
	r.RichResults, r.AMP = known(ins.RichResultsVerdict), known(ins.AMPVerdict)
	r.SearchConsoleURL = ins.Link

	for _, rr := range ins.RichResults {
		r.RichResultTypes = append(r.RichResultTypes, RichResultOutput{
			Type: value(rr.Type), Items: rr.Items, Issues: issueTexts(rr.Issues, detailed),
		})
	}

	if detailed {
		r.CrawledAs = known(ins.CrawledAs)
		r.Sitemaps, r.ReferringURLs = values(ins.Sitemaps), values(ins.ReferringURLs)
		r.AMPIssues = issueTexts(ins.AMPIssues, true)
	}
}

// severityError is Google's severity of an issue that blocks a feature.
const severityError = "ERROR"

// issueTexts words the issues of a page, errors first, at most listCap of
// them. Warnings are left out unless all is set.
func issueTexts(issues []searchconsole.Issue, all bool) []string {
	var errs, warnings []string

	for _, i := range issues {
		if i.Severity == severityError {
			errs = append(errs, "error: "+value(i.Message))
		} else if all {
			warnings = append(warnings, "warning: "+value(i.Message))
		}
	}

	out := slices.Concat(errs, warnings)

	return out[:min(len(out), listCap)]
}

// known is an enumeration value of Google, "" for its "no value" one.
func known(s string) string {
	if strings.HasSuffix(s, unspecifiedSuffix) {
		return ""
	}

	return value(s)
}
