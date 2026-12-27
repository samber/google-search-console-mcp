package tools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/samber/google-search-console-mcp/internal/limits"
	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

// toolSpecs is every tool with its hints.
var toolSpecs = map[string]struct{ readOnly, destructive bool }{
	toolListProperties:   {readOnly: true},
	toolQueryAnalytics:   {readOnly: true},
	toolCompareAnalytics: {readOnly: true},
	toolFindOverlaps:     {readOnly: true},
	toolInspectURLs:      {readOnly: true},
	toolListSitemaps:     {readOnly: true},
	toolAddProperties:    {},
	toolSubmitSitemaps:   {},
	toolDeleteProperties: {destructive: true},
	toolDeleteSitemaps:   {destructive: true},
}

func listTools(t *testing.T, h *harness) map[string]*mcp.Tool {
	t.Helper()

	got := map[string]*mcp.Tool{}

	for tool, err := range h.session.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatalf("list tools: %v", err)
		}

		got[tool.Name] = tool
	}

	return got
}

// TestToolAnnotations requires what both directories reject tools without:
// Claude's wants a title, OpenAI's wants every hint set explicitly.
func TestToolAnnotations(t *testing.T) {
	t.Parallel()

	got := listTools(t, newHarness(t))
	if len(got) != len(toolSpecs) {
		t.Errorf("tools = %d, want %d", len(got), len(toolSpecs))
	}

	for name, want := range toolSpecs {
		tool := got[name]
		if tool == nil || tool.Annotations == nil {
			t.Errorf("%s: want the tool with annotations", name)
			continue
		}

		// A pointer comparison by value: a hint left out is nil, not false.
		a, no := tool.Annotations, false
		if a.ReadOnlyHint != want.readOnly || !reflect.DeepEqual(a.DestructiveHint, &want.destructive) || !reflect.DeepEqual(a.OpenWorldHint, &no) {
			t.Errorf("%s: hints = %+v, want read only %v, destructive %v, open world false, all explicit", name, a, want.readOnly, want.destructive)
		}

		if tool.Title == "" || a.Title != tool.Title || tool.OutputSchema == nil {
			t.Errorf("%s: want a title, repeated in the annotations, and an output schema", name)
		}

		if want.destructive && !strings.Contains(tool.Description, "confirmation") {
			t.Errorf("%s: the description does not ask for the user's confirmation", name)
		}
	}
}

// TestWritesChargeTheWriteBucket: a write must never run on the read budget.
func TestWritesChargeTheWriteBucket(t *testing.T) {
	t.Parallel()

	for name, spec := range toolSpecs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// One write per minute: a second write call is refused.
			h := newHarness(t, func(d *Deps) { d.Limiter = limits.New(1000, 1) })
			args := validArgs[name]
			h.ok(name, args, nil)

			if refused := h.call(name, args).IsError; refused == spec.readOnly {
				t.Errorf("second call refused = %v for a tool with read only %v", refused, spec.readOnly)
			}
		})
	}
}

// validArgs is one valid call per tool.
var validArgs = map[string]map[string]any{
	toolListProperties:   {},
	toolQueryAnalytics:   {argProperty: testDomain},
	toolCompareAnalytics: {argProperty: testDomain},
	toolFindOverlaps:     {argProperty: testDomain},
	toolInspectURLs:      {argProperty: testDomain, argURLs: []string{testPage}},
	toolListSitemaps:     {argProperty: testDomain},
	toolAddProperties:    {argProperties: []string{testDomain}},
	toolSubmitSitemaps:   {argProperty: testDomain, argSitemaps: []string{testSitemap}},
	toolDeleteProperties: {argProperties: []string{testDomain}},
	toolDeleteSitemaps:   {argProperty: testDomain, argSitemaps: []string{testSitemap}},
}

func TestListProperties(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	var out ListPropertiesOutput

	h.ok(toolListProperties, map[string]any{}, &out)

	want := []PropertyOutput{
		{Property: testPrefix, Kind: kindURLPrefix, Permission: "unverified"},
		{Property: testPlatform, Kind: kindPlatform, Permission: "full_user", Platform: "YOUTUBE", Handle: "@ada"},
		{Property: testDomain, Kind: kindDomain, Permission: "owner"},
	}
	if !reflect.DeepEqual(out.Properties, want) {
		t.Errorf("properties = %+v, want %+v", out.Properties, want)
	}

	if got := h.toucher.ids(); !slices.Equal(got, []string{testUserID}) {
		t.Errorf("touched users = %v", got)
	}
}

func TestPropertyWrites_OneResultPerItem(t *testing.T) {
	t.Parallel()

	for tool, method := range map[string]string{toolAddProperties: methodAdd, toolDeleteProperties: methodDelete} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.setItemErr(testPrefix, searchconsole.ErrNoAccess)

			var out BatchOutput

			h.ok(tool, map[string]any{argProperties: []string{testDomain, testPrefix, "example.com", testPlatform, testDomain}}, &out)

			var got []string
			for _, r := range out.Results {
				got = append(got, r.Status)
			}

			if want := []string{itemOK, itemError, itemError, itemError, itemError}; !slices.Equal(got, want) {
				t.Errorf("statuses = %v, want %v", got, want)
			}

			// The malformed id, the platform property and the repeated one
			// never reach Google.
			if ids := h.client.sentIDs(); !slices.Equal(ids, []string{testPrefix, testDomain}) || h.client.callsOf(method) != 2 {
				t.Errorf("Google received %v (%d calls)", ids, h.client.callsOf(method))
			}

			for i, want := range map[int]string{1: msgNoAccess, 2: "must look like", 3: "platform property", 4: "same as item 0"} {
				if !strings.Contains(out.Results[i].Error, want) {
					t.Errorf("item %d error = %q, want %q", i, out.Results[i].Error, want)
				}
			}

			if !strings.Contains(out.Summary, "4 failed: item 1, 2, 3, 4") {
				t.Errorf("summary = %q", out.Summary)
			}
		})
	}
}

// TestAddProperties_SaysUnverified: Google adds a property without data, and
// only the user can prove ownership.
func TestAddProperties_SaysUnverified(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	var out BatchOutput

	h.ok(toolAddProperties, map[string]any{argProperties: []string{testDomain}}, &out)

	if !strings.Contains(out.Summary, "until the user verifies ownership") {
		t.Errorf("summary = %q, want the verification step", out.Summary)
	}
}

// TestWrites_AccountFailure: a failure of the whole account fails the call when
// nothing changed, and keeps the results when an item did.
func TestWrites_AccountFailure(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.setErr(methodSubmit, searchconsole.ErrUpstreamAuth)
	h.fail(toolSubmitSitemaps, validArgs[toolSubmitSitemaps], msgUpstreamAuth)

	h = newHarness(t)
	h.client.setItemErr(testSitemap, searchconsole.ErrQuotaExceeded)

	// Items run side by side: the refused one waits until the other is sent.
	sent := make(chan struct{})
	h.client.before = func(id string) {
		if id == testSitemap {
			<-sent
			return
		}

		close(sent)
	}

	var out BatchOutput

	h.ok(toolSubmitSitemaps, map[string]any{argProperty: testDomain, argSitemaps: []string{testPrefix + "a.xml", testSitemap}}, &out)

	if out.Results[0].Status != itemOK || out.Results[1].Status != itemError || out.Results[1].Error != msgQuota {
		t.Errorf("results = %+v, want the first submitted and the quota on the second", out.Results)
	}
}

func TestSitemaps(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.sitemaps = []searchconsole.Sitemap{
		{
			URL: testSitemap, Type: "sitemap", Index: true, LastSubmitted: "2026-12-01T00:00:00Z", Errors: 1, Warnings: 2,
			Contents: []searchconsole.SitemapContent{{Type: typeWeb, Submitted: 120}, {Type: typeImage, Submitted: 4}},
		},
		{URL: testPrefix + "b.xml", Pending: true},
	}

	var out ListSitemapsOutput

	h.ok(toolListSitemaps, map[string]any{argProperty: testDomain, argLimit: 1}, &out)

	want := []SitemapOutput{{
		Sitemap: testSitemap, Type: "sitemap", Index: true, LastSubmitted: "2026-12-01T00:00:00Z", Errors: 1, Warnings: 2,
		SubmittedURLs: map[string]int64{"web": 120, typeImage: 4},
	}}
	if !reflect.DeepEqual(out.Sitemaps, want) || out.Total != 2 {
		t.Errorf("list_sitemaps = %+v, want %+v of 2", out, want)
	}

	h.fail(toolListSitemaps, map[string]any{argProperty: testPlatform}, "this is a platform property (a social profile): it has search performance data only")

	h.client.setErr(methodSitemaps, searchconsole.ErrNotFound)
	h.fail(toolListSitemaps, map[string]any{argProperty: testDomain}, msgSitemapNotFound)

	h.client.setErr(methodDeleteSitemap, searchconsole.ErrNotFound)

	var del BatchOutput

	h.ok(toolDeleteSitemaps, map[string]any{argProperty: testDomain, argSitemaps: []string{testSitemap, "sitemap.xml"}}, &del)

	if del.Results[0].Error != msgSitemapNotFound || !strings.Contains(del.Results[1].Error, "full URL") {
		t.Errorf("delete results = %+v", del.Results)
	}
}

// inspectHarness serves a page that Google crawled but did not index, and
// refuses a second one.
func inspectHarness(t *testing.T) (*harness, map[string]any) {
	t.Helper()

	h := newHarness(t)
	h.client.inspection = searchconsole.Inspection{
		Verdict: "NEUTRAL", CoverageState: "Crawled - currently not indexed", RobotsTxtState: "ROBOTS_TXT_STATE_UNSPECIFIED",
		IndexingState: "INDEXING_ALLOWED", PageFetchState: "SUCCESSFUL", CrawledAs: "MOBILE",
		GoogleCanonical: testPrefix, UserCanonical: testPage, ReferringURLs: []string{testPrefix},
		RichResultsVerdict: "FAIL", RichResults: []searchconsole.RichResult{{Type: "FAQ", Items: 1, Issues: []searchconsole.Issue{
			{Severity: "WARNING", Message: "optional"}, {Severity: "ERROR", Message: "missing"},
		}}},
	}
	h.client.setItemErr(testPrefix+"404", searchconsole.ErrInvalidArgument)

	return h, map[string]any{argProperty: testDomain, argURLs: []string{testPage, "https://other.com/", "pricing", testPrefix + "404"}}
}

func TestInspectURLs(t *testing.T) {
	t.Parallel()

	h, args := inspectHarness(t)

	var out InspectOutput

	h.ok(toolInspectURLs, args, &out)

	notIndexed := false

	first := out.Results[0]
	if !reflect.DeepEqual(first.Indexed, &notIndexed) || first.Coverage != "Crawled - currently not indexed" || first.GoogleCanonical != testPrefix || first.RobotsTxt != "" {
		t.Errorf("first result = %+v", first)
	}

	if first.CrawledAs != "" || first.ReferringURLs != nil || !reflect.DeepEqual(first.RichResultTypes[0].Issues, []string{"error: missing"}) {
		t.Errorf("concise result carries details: %+v", first)
	}

	for i, want := range map[int]string{1: "outside the property", 2: "full URL", 3: msgInvalidArgument} {
		if r := out.Results[i]; r.Status != itemError || !strings.Contains(r.Error, want) || r.Indexed != nil {
			t.Errorf("result %d = %+v, want error %q", i, r, want)
		}
	}

	if n := h.client.callsOf(methodInspect); n != 2 {
		t.Errorf("inspections = %d, want 2: a refused URL must not spend the daily quota", n)
	}
}

func TestInspectURLs_Detailed(t *testing.T) {
	t.Parallel()

	h, args := inspectHarness(t)
	args["response_format"] = formatDetailed

	var out InspectOutput

	h.ok(toolInspectURLs, args, &out)

	if first := out.Results[0]; first.CrawledAs != "MOBILE" || !reflect.DeepEqual(first.RichResultTypes[0].Issues, []string{"error: missing", "warning: optional"}) {
		t.Errorf("detailed result = %+v", first)
	}
}

func TestInspectURLs_Refused(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.setErr(methodInspect, searchconsole.ErrQuotaExceeded)
	h.fail(toolInspectURLs, validArgs[toolInspectURLs], msgQuota)
	h.fail(toolInspectURLs, map[string]any{argProperty: testPlatform, argURLs: []string{testPage}},
		"this is a platform property (a social profile): it has search performance data only")
}

// TestInspectURLs_ChargesTheFanOut: 20 URLs cost 3 read tokens, not 1.
func TestInspectURLs_ChargesTheFanOut(t *testing.T) {
	t.Parallel()

	urls := make([]string, maxInspectItems)
	for i := range urls {
		urls[i] = fmt.Sprintf("%sp%d", testPrefix, i)
	}

	// 18 reads per minute: a burst of 3.
	h := newHarness(t, func(d *Deps) { d.Limiter = limits.New(18, 1000) })
	h.ok(toolInspectURLs, map[string]any{argProperty: testDomain, argURLs: urls}, nil)

	if res := h.call(toolListProperties, map[string]any{}); !res.IsError || !strings.HasPrefix(resultText(res), msgRateLimitedPrefix) {
		t.Errorf("call after a full batch = %q, want rate limited", resultText(res))
	}
}

// TestBatchWrites_ChargeTheFanOut: 10 sitemaps cost 2 write tokens, not 1 and
// not 1 of each bucket.
func TestBatchWrites_ChargeTheFanOut(t *testing.T) {
	t.Parallel()

	sitemaps := make([]string, maxSitemapItems)
	for i := range sitemaps {
		sitemaps[i] = fmt.Sprintf("%ss%d.xml", testPrefix, i)
	}

	// 12 writes per minute: a burst of 2.
	h := newHarness(t, func(d *Deps) { d.Limiter = limits.New(1000, 12) })
	h.ok(toolSubmitSitemaps, map[string]any{argProperty: testDomain, argSitemaps: sitemaps}, nil)

	if res := h.call(toolSubmitSitemaps, validArgs[toolSubmitSitemaps]); !res.IsError || !strings.HasPrefix(resultText(res), msgRateLimitedPrefix) {
		t.Errorf("write after a full batch = %q, want rate limited", resultText(res))
	}
}

// TestArrayBounds_Schema: an oversized or empty array is refused by the schema,
// and the refusal is logged without the arguments.
func TestArrayBounds_Schema(t *testing.T) {
	t.Parallel()

	many := func(n int) []string { return slices.Repeat([]string{testPage}, n) }

	cases := []struct {
		tool string
		args map[string]any
	}{
		{toolAddProperties, map[string]any{argProperties: many(maxAddProperties + 1)}},
		{toolDeleteProperties, map[string]any{argProperties: many(maxDeleteProperties + 1)}},
		{toolDeleteProperties, map[string]any{argProperties: []string{}}},
		{toolInspectURLs, map[string]any{argProperty: testDomain, argURLs: many(maxInspectItems + 1)}},
		{toolSubmitSitemaps, map[string]any{argProperty: testDomain, argSitemaps: many(maxSitemapItems + 1)}},
		{toolDeleteSitemaps, map[string]any{argProperty: testDomain, argSitemaps: []string{}}},
		{toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: slices.Repeat([]string{dimQuery}, maxDimensions+1)}},
	}
	for _, tc := range cases {
		h, buf := logHarness(t, slog.LevelInfo)
		if res := h.call(tc.tool, tc.args); !res.IsError {
			t.Errorf("%s accepted an array out of bounds", tc.tool)
		}

		lines := buf.lines(t, msgInputRejectedLog)
		if len(lines) != 1 || lines[0][keyTool] != tc.tool || strings.Contains(buf.String(), testPage) {
			t.Errorf("%s: rejection lines = %v", tc.tool, lines)
		}
	}
}

// TestArrayBounds_Handler: the handlers check the same bounds with the schema
// out of the way.
func TestArrayBounds_Handler(t *testing.T) {
	t.Parallel()

	ts, c, ctx := toolset{}, newFakeClient(), context.Background()
	many := func(n int) []string { return slices.Repeat([]string{testPage}, n) }

	_, addErr := ts.addProperties(ctx, c, PropertiesInput{Properties: many(maxAddProperties + 1)})
	_, delErr := ts.deleteProperties(ctx, c, PropertiesInput{Properties: many(maxDeleteProperties + 1)})
	_, inspectErr := ts.inspectURLs(ctx, c, InspectInput{Property: testDomain, URLs: many(maxInspectItems + 1)})
	_, sitemapErr := ts.submitSitemaps(ctx, c, SitemapsInput{Property: testDomain})
	_, dimErr := ts.queryAnalytics(ctx, c, QueryAnalyticsInput{Property: testDomain, Dimensions: slices.Repeat([]string{dimQuery}, maxDimensions+1)})
	_, filterErr := ts.queryAnalytics(ctx, c, QueryAnalyticsInput{Property: testDomain, Filters: slices.Repeat([]FilterInput{{Dimension: dimQuery, Value: "a"}}, maxFilters+1)})

	for name, err := range map[string]error{"add": addErr, "delete": delErr, "inspect": inspectErr, "sitemaps": sitemapErr, "dimensions": dimErr, "filters": filterErr} {
		if err == nil || !strings.Contains(err.Error(), "must hold") {
			t.Errorf("%s: err = %v, want a bound", name, err)
		}
	}

	if len(c.calls) != 0 {
		t.Errorf("Google calls = %v, want none", c.calls)
	}
}

func TestUpstreamAuthMessage(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.factory.setErr(searchconsole.ErrUpstreamAuth)
	h.fail(toolListProperties, map[string]any{}, "Google access was revoked; reconnect this connector")
}

func TestGoogleRateLimitRoundsUp(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.client.setErr(methodList, searchconsole.RateLimitedError{RetryAfter: 1500 * time.Millisecond})
	h.fail(toolListProperties, map[string]any{}, "rate limited, retry after 2s")
}

func TestBoundText(t *testing.T) {
	t.Parallel()

	if got := value("a\x1b[31m\nb\tc\xff  d"); got != "a[31m b c d" {
		t.Errorf("value = %q, want one clean line", got)
	}

	if got, cut := boundText("héllo", 2); got != "hé" || !cut {
		t.Errorf("boundText = %q, %v", got, cut)
	}
}

func TestForEachRaisesItemPanics(t *testing.T) {
	t.Parallel()

	defer func() {
		r := recover()

		ip, ok := r.(itemPanic)
		if !ok || ip.value != "boom" || !strings.Contains(string(ip.stack), "TestForEachRaisesItemPanics") {
			t.Errorf("recovered %v, want the item's panic with its own stack raised in the caller", r)
		}
	}()

	forEach(context.Background(), 3, func(_ context.Context, i int) {
		if i == 1 {
			panic("boom")
		}
	})

	t.Error("forEach returned, want a panic")
}

func TestForEach_ReportsItemsNotStarted(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// A done context and a free slot are both ready: each item either starts
	// or is reported, never neither.
	started := make([]bool, 50)
	notStarted := forEach(ctx, len(started), func(_ context.Context, i int) { started[i] = true })

	for i, ran := range started {
		if ran == slices.Contains(notStarted, i) {
			t.Errorf("item %d: started %v, reported not started %v", i, ran, !ran)
		}
	}
}

func TestClassifySplitsItemAndCallFailures(t *testing.T) {
	t.Parallel()

	for _, err := range []error{
		searchconsole.ErrNotFound, searchconsole.ErrInvalidArgument, searchconsole.ErrNoAccess,
		searchconsole.UpstreamStatusError{Op: "x", Status: 500},
	} {
		if text, fatal := classify(err, "nf"); fatal != nil || text == "" {
			t.Errorf("classify(%v) = %q, %v; want an item error", err, text, fatal)
		}
	}

	for _, err := range []error{
		searchconsole.ErrUpstreamAuth,
		searchconsole.ErrQuotaExceeded,
		searchconsole.RateLimitedError{RetryAfter: time.Second},
		searchconsole.UnreachableError{Op: "x", Err: errors.New("down")},
		context.Canceled,
		errors.New("unknown"),
	} {
		if _, fatal := classify(err, "nf"); fatal == nil {
			t.Errorf("classify(%v) is not fatal", err)
		}
	}
}
