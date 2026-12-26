package google

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

func (e *testEnv) client(t *testing.T) searchconsole.Client {
	t.Helper()

	c, err := e.up.SearchConsole(context.Background(), e.userID)
	if err != nil {
		t.Fatalf("SearchConsole: %v", err)
	}

	return c
}

// googleError answers like Google: a legacy error item carrying reason, and a
// message no error of this server may repeat.
func googleError(w http.ResponseWriter, code int, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = fmt.Fprintf(w, `{"error":{"code":%d,"message":"private detail","errors":[{"reason":%q,"message":"private detail"}]}}`, code, reason)
}

// Calls of each method, on fixed arguments.
func callSites(c searchconsole.Client) error {
	_, err := c.ListProperties(context.Background())
	return err
}

func callAddSite(c searchconsole.Client) error {
	return c.AddProperty(context.Background(), testProperty)
}

func callDeleteSite(c searchconsole.Client) error {
	return c.DeleteProperty(context.Background(), testProperty)
}

func callQuery(c searchconsole.Client) error {
	_, err := c.QueryAnalytics(context.Background(), testProperty, searchconsole.AnalyticsQuery{Limit: 1})
	return err
}

func callInspect(c searchconsole.Client) error {
	_, err := c.InspectURL(context.Background(), testProperty, testPage)
	return err
}

func callSitemaps(c searchconsole.Client) error {
	_, err := c.ListSitemaps(context.Background(), testProperty, "")
	return err
}

func callSubmit(c searchconsole.Client) error {
	return c.SubmitSitemap(context.Background(), testProperty, testSitemap)
}

func callDeleteSitemap(c searchconsole.Client) error {
	return c.DeleteSitemap(context.Background(), testProperty, testSitemap)
}

func TestReads_MapGoogleAnswers(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	c, ctx := env.client(t), context.Background()

	props, err := c.ListProperties(ctx)
	if want := []searchconsole.Property{
		{ID: testProperty, Permission: "siteOwner"},
		{ID: "sc-creator-profile:youtube/ada", Permission: "siteFullUser", Platform: "YOUTUBE", Handle: "@ada"},
	}; err != nil || !reflect.DeepEqual(props, want) {
		t.Errorf("ListProperties = %+v, %v; want %+v", props, err, want)
	}

	ins, err := c.InspectURL(ctx, testProperty, testPage)
	if want := (searchconsole.Inspection{
		Verdict: "PASS", CoverageState: "Submitted and indexed", RobotsTxtState: "ALLOWED",
		IndexingState: "INDEXING_ALLOWED", PageFetchState: "SUCCESSFUL", LastCrawlTime: "2026-12-20T10:00:00Z",
		CrawledAs: "MOBILE", GoogleCanonical: testPage, UserCanonical: testPage,
		Sitemaps: []string{testSitemap}, ReferringURLs: []string{"https://example.com/"},
		Link: "https://search.google.com/search-console/inspect?x=1", RichResultsVerdict: "FAIL",
		// The same issue on two items is listed once.
		RichResults: []searchconsole.RichResult{{Type: "FAQ", Items: 2, Issues: []searchconsole.Issue{{Severity: "ERROR", Message: "Missing field"}}}},
		AMPVerdict:  "FAIL", AMPIssues: []searchconsole.Issue{{Severity: "WARNING", Message: "Bad AMP tag"}},
	}); err != nil || !reflect.DeepEqual(ins, want) {
		t.Errorf("InspectURL = %+v, %v; want %+v", ins, err, want)
	}

	_, body, _, _ := env.fake.last(routeInspect)
	wantJSON(t, body, `{"inspectionUrl":"https://example.com/pricing","siteUrl":"sc-domain:example.com","languageCode":"en-US"}`)

	maps, err := c.ListSitemaps(ctx, testProperty, "https://example.com/index.xml")
	if want := []searchconsole.Sitemap{{
		URL: testSitemap, Type: "sitemap", Index: true, LastSubmitted: "2026-12-01T00:00:00Z",
		LastDownloaded: "2026-12-02T00:00:00Z", Errors: 1, Warnings: 2,
		Contents: []searchconsole.SitemapContent{{Type: "web", Submitted: 120}},
	}}; err != nil || !reflect.DeepEqual(maps, want) {
		t.Errorf("ListSitemaps = %+v, %v; want %+v", maps, err, want)
	}

	query, _, _, _ := env.fake.last(routeSitemaps)
	if v, _ := url.ParseQuery(query); v.Get("sitemapIndex") != "https://example.com/index.xml" {
		t.Errorf("ListSitemaps query = %q, want the sitemap index", query)
	}
}

func TestQueryAnalytics_RequestAndAnswer(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)

	got, err := env.client(t).QueryAnalytics(context.Background(), testProperty, searchconsole.AnalyticsQuery{
		StartDate: "2026-12-01", EndDate: "2026-12-07", Dimensions: []string{"query", "page"},
		Filters: []searchconsole.Filter{
			{Dimension: "country", Operator: "equals", Expression: "fra"},
			{Dimension: "query", Operator: "includingRegex", Expression: "^go"},
		},
		Type: "discover", Scope: "generativeAi", DataState: "all", Aggregation: "byPage", Limit: 101, Offset: 100,
	})
	if err != nil {
		t.Fatalf("QueryAnalytics: %v", err)
	}

	want := searchconsole.AnalyticsResult{
		Rows: []searchconsole.AnalyticsRow{{
			Keys: []string{"go generics", "https://example.com/"}, Clicks: 12, Impressions: 340, CTR: 0.0352941, Position: 4.25,
		}},
		Aggregation: "byPage", FirstIncomplete: "2026-12-24",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("QueryAnalytics = %+v, want %+v", got, want)
	}

	// One group: Google combines the filters of a group with AND.
	_, body, _, _ := env.fake.last(routeQuery)
	wantJSON(t, body, `{"startDate":"2026-12-01","endDate":"2026-12-07","dimensions":["query","page"],
		"dimensionFilterGroups":[{"filters":[
			{"dimension":"country","operator":"equals","expression":"fra"},
			{"dimension":"query","operator":"includingRegex","expression":"^go"}]}],
		"type":"discover","scope":"generativeAi","dataState":"all","aggregationType":"byPage","rowLimit":101,"startRow":100}`)
}

func wantJSON(t *testing.T, got []byte, want string) {
	t.Helper()

	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("decode %s: %v", got, err)
	}

	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("decode the expected body: %v", err)
	}

	if !reflect.DeepEqual(g, w) {
		t.Errorf("request body = %s, want %s", got, want)
	}
}

// TestWrites_ReachTheirRoute: each write sends its own verb on the escaped id;
// the fake fails the test on any other path.
func TestWrites_ReachTheirRoute(t *testing.T) {
	t.Parallel()

	for rt, call := range map[string]func(searchconsole.Client) error{
		routeAddSite: callAddSite, routeDeleteSite: callDeleteSite,
		routeSubmitSitemap: callSubmit, routeDeleteSitemap: callDeleteSitemap,
	} {
		t.Run(rt, func(t *testing.T) {
			t.Parallel()

			env := newTestEnv(t)
			if err := call(env.client(t)); err != nil {
				t.Fatalf("%s: %v", rt, err)
			}

			if n := env.fake.count(rt); n != 1 {
				t.Errorf("calls = %d, want 1", n)
			}
		})
	}
}

// errorMappingCase is one upstream failure and the error the client must map it to.
type errorMappingCase struct {
	name      string
	route     string
	code      int
	reason    string
	header    map[string]string
	call      func(searchconsole.Client) error
	wantIs    error
	wantRetry time.Duration // RateLimitedError.RetryAfter, 0 when not rate limited
	wantHits  int
}

// assertMappedError checks the mapped error, the absence of leaked upstream details and the attempt count.
func assertMappedError(t *testing.T, env *testEnv, tc errorMappingCase, err error) {
	t.Helper()

	if err == nil {
		t.Fatal("err = nil")
	}

	if strings.Contains(err.Error(), "private detail") {
		t.Errorf("error leaks the Google response body: %v", err)
	}

	if tc.wantIs != nil && !errors.Is(err, tc.wantIs) {
		t.Errorf("err = %v, want %v", err, tc.wantIs)
	}

	var rl searchconsole.RateLimitedError
	if gotRL := errors.As(err, &rl); gotRL != (tc.wantRetry != 0) || rl.RetryAfter != tc.wantRetry {
		t.Errorf("err = %v (rate limited %v, retry %v), want retry %v", err, gotRL, rl.RetryAfter, tc.wantRetry)
	}

	if tc.wantIs == nil && tc.wantRetry == 0 && !strings.Contains(err.Error(), strconv.Itoa(tc.code)) {
		t.Errorf("err = %v, want the HTTP status", err)
	}

	if n := env.fake.count(tc.route); n != tc.wantHits {
		t.Errorf("hits = %d, want %d", n, tc.wantHits)
	}
}

func TestErrorMapping(t *testing.T) {
	t.Parallel()

	cases := []errorMappingCase{
		{name: "404", route: routeQuery, code: 404, call: callQuery, wantIs: searchconsole.ErrNotFound, wantHits: 1},
		{name: "400", route: routeQuery, code: 400, reason: "invalidParameter", call: callQuery, wantIs: searchconsole.ErrInvalidArgument, wantHits: 1},
		{name: "403 on the property", route: routeQuery, code: 403, reason: "forbidden", call: callQuery, wantIs: searchconsole.ErrNoAccess, wantHits: 1},
		{name: "403 quota", route: routeQuery, code: 403, reason: "quotaExceeded", call: callQuery, wantIs: searchconsole.ErrQuotaExceeded, wantHits: 1},
		{name: "429 quota", route: routeInspect, code: 429, reason: "quotaExceeded", call: callInspect, wantIs: searchconsole.ErrQuotaExceeded, wantHits: 1},
		{name: "403 rate limit", route: routeQuery, code: 403, reason: "userRateLimitExceeded", call: callQuery, wantRetry: 30 * time.Second, wantHits: 1},
		{name: "403 api disabled is the operator's", route: routeSites, code: 403, reason: "accessNotConfigured", call: callSites, wantHits: 1},
		{name: "429 with Retry-After", route: routeSites, code: 429, reason: "rateLimitExceeded", header: map[string]string{"Retry-After": "7"}, call: callSites, wantRetry: 7 * time.Second, wantHits: 1},
		{name: "429 default Retry-After", route: routeSites, code: 429, call: callSites, wantRetry: 30 * time.Second, wantHits: 1},
		{name: "401 refreshed and retried once", route: routeSites, code: 401, call: callSites, wantIs: searchconsole.ErrUpstreamAuth, wantHits: 2},
		{name: "503 read retried once", route: routeSitemaps, code: 503, call: callSitemaps, wantHits: 2},
		{name: "503 add retried once", route: routeAddSite, code: 503, call: callAddSite, wantHits: 2},
		{name: "503 submit retried once", route: routeSubmitSitemap, code: 503, call: callSubmit, wantHits: 2},
		{name: "503 delete property not retried", route: routeDeleteSite, code: 503, call: callDeleteSite, wantHits: 1},
		{name: "503 delete sitemap not retried", route: routeDeleteSitemap, code: 503, call: callDeleteSitemap, wantHits: 1},
		{name: "404 delete property", route: routeDeleteSite, code: 404, call: callDeleteSite, wantIs: searchconsole.ErrNotFound, wantHits: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := newTestEnv(t)
			env.fake.override = func(w http.ResponseWriter, _ *http.Request, rt string) bool {
				if rt != tc.route {
					return false
				}

				for k, v := range tc.header {
					w.Header().Set(k, v)
				}

				googleError(w, tc.code, tc.reason)

				return true
			}

			assertMappedError(t, env, tc, tc.call(env.client(t)))
		})
	}
}

// TestErrorReasons_ErrorInfo: the reason of Google's newer error format counts
// like the one of the older format.
func TestErrorReasons_ErrorInfo(t *testing.T) {
	t.Parallel()

	err := mapStatus(opListProperties, &googleapi.Error{
		Code: http.StatusForbidden,
		Body: `{"error":{"code":403,"details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"SERVICE_DISABLED"}]}}`,
	})

	if want := (searchconsole.UpstreamStatusError{Op: opListProperties, Status: http.StatusForbidden}); !errors.Is(err, want) {
		t.Errorf("err = %v, want %v", err, want)
	}
}

func TestRead_RetriesOnceThenSucceeds(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.fake.override = func(w http.ResponseWriter, _ *http.Request, rt string) bool {
		if rt == routeSites && env.fake.count(routeSites) == 1 {
			googleError(w, http.StatusInternalServerError, "backendError")
			return true
		}

		return false
	}

	if err := callSites(env.client(t)); err != nil {
		t.Fatalf("ListProperties: %v", err)
	}
}

func TestMalformedJSON(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)

	env.fake.override = func(w http.ResponseWriter, _ *http.Request, rt string) bool {
		if rt != routeSites {
			return false
		}

		w.Header().Set("Content-Type", "application/json")
		env.fake.write(w, `{"siteEntry": [{`)

		return true
	}
	if _, err := env.client(t).ListProperties(context.Background()); err == nil {
		t.Fatal("err = nil, want a decode error")
	}
}

func TestSlowResponse(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	release := make(chan struct{})

	t.Cleanup(func() { close(release) })

	env.fake.override = func(_ http.ResponseWriter, r *http.Request, rt string) bool {
		if rt != routeSites {
			return false
		}

		select {
		case <-r.Context().Done():
		case <-release:
		}

		return true
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)

	go func() {
		_, err := env.client(t).ListProperties(ctx)
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ListProperties did not return after its context expired")
	}
}

func TestErrorsNeverCarryProperty(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	// Dropping the connection makes net/http return a *url.Error, whose text
	// holds the request URL; a cancelled context would not, since gensupport
	// then returns the bare context error.
	env.fake.override = func(w http.ResponseWriter, _ *http.Request, rt string) bool {
		if rt != "" {
			return false
		}

		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("response writer is not a Hijacker")
			return false
		}

		conn, _, err := hj.Hijack()
		if err != nil {
			t.Errorf("Hijack: %v", err)
			return true
		}

		if err := conn.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}

		return true
	}

	_, err := env.client(t).ListSitemaps(context.Background(), "sc-domain:secret-name", "")
	if err == nil {
		t.Fatal("err = nil")
	}

	if n := env.fake.count(""); n < 1 {
		t.Fatalf("calls = %d, want the request sent", n)
	}

	if strings.Contains(err.Error(), "secret-name") {
		t.Errorf("error leaks the property: %v", err)
	}
}

type hookCall struct {
	method string
	code   int
}

func TestCallHook_ObservesEveryAttempt(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)

	var calls []hookCall

	env.up.onCall = func(_ context.Context, method string, code int, d time.Duration) {
		if d < 0 {
			t.Errorf("negative duration %v", d)
		}

		calls = append(calls, hookCall{method, code})
	}
	env.fake.override = func(w http.ResponseWriter, _ *http.Request, rt string) bool {
		if rt == routeSites && env.fake.count(routeSites) == 1 {
			googleError(w, http.StatusInternalServerError, "backendError")
			return true
		}

		return false
	}

	c := env.client(t)
	if err := callSites(c); err != nil {
		t.Fatalf("ListProperties: %v", err)
	}

	if err := callDeleteSite(c); err != nil {
		t.Fatalf("DeleteProperty: %v", err)
	}

	want := []hookCall{{opListProperties, http.StatusInternalServerError}, {opListProperties, http.StatusOK}, {opDeleteProperty, http.StatusOK}}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Fatalf("hook calls = %v, want %v", calls, want)
	}
}

func TestUpstreamStatusError(t *testing.T) {
	t.Parallel()

	err := mapError("list", &googleapi.Error{Code: http.StatusBadGateway, Body: "secret body"})

	var ue searchconsole.UpstreamStatusError
	if !errors.As(err, &ue) || ue.Status != http.StatusBadGateway || ue.Op != "list" {
		t.Fatalf("mapError = %#v, want UpstreamStatusError list 502", err)
	}

	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("error carries the body: %v", err)
	}

	if callStatus(errors.New("dial tcp: refused")) != statusNoResponse {
		t.Fatal("transport error must report no status")
	}
}

func TestMapError_TransportErrors(t *testing.T) {
	t.Parallel()

	const queryURL = "https://searchconsole.googleapis.com/webmasters/v3/sites/private-name/sitemaps"

	cases := []struct {
		name string
		err  error
	}{
		{"dns", &url.Error{Op: http.MethodGet, URL: queryURL, Err: &net.OpError{
			Op: "dial", Net: "tcp",
			Err: &net.DNSError{Err: "no such host", Name: "searchconsole.googleapis.com", IsNotFound: true},
		}}},
		{"refused", &url.Error{Op: http.MethodGet, URL: queryURL, Err: &net.OpError{
			Op: "dial", Net: "tcp",
			Err: syscall.ECONNREFUSED,
		}}},
		{"client timeout", &url.Error{Op: http.MethodGet, URL: queryURL, Err: os.ErrDeadlineExceeded}},
		{"dropped", &url.Error{Op: http.MethodGet, URL: queryURL, Err: io.EOF}},
		{"deadline", context.DeadlineExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := mapError(opListSitemaps, tc.err)

			if _, ok := errors.AsType[searchconsole.UnreachableError](err); !ok {
				t.Fatalf("mapError = %T %v, want UnreachableError", err, err)
			}

			if strings.Contains(err.Error(), "private-name") || strings.Contains(err.Error(), "https://") {
				t.Errorf("error carries the URL: %v", err)
			}
		})
	}
	// Google answered: not a transport error.
	if err := mapError(opListSitemaps, &url.Error{Op: http.MethodGet, URL: queryURL, Err: errors.New("token endpoint returned HTTP 400")}); errors.As(err, new(searchconsole.UnreachableError)) {
		t.Errorf("non-network url.Error mapped to unreachable: %v", err)
	}
}

func TestMapError_Canceled(t *testing.T) {
	t.Parallel()

	err := mapError(opListProperties, context.Canceled)
	if !errors.Is(err, context.Canceled) || errors.As(err, new(searchconsole.UnreachableError)) {
		t.Errorf("mapError(canceled) = %v, want context.Canceled, not unreachable", err)
	}
}

func TestRead_ConnectionRefusedIsUnreachable(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	env.up.apiURL = closed.URL + "/"
	_, err := env.client(t).ListProperties(context.Background())

	if _, ok := errors.AsType[searchconsole.UnreachableError](err); !ok {
		t.Fatalf("err = %T %v, want UnreachableError", err, err)
	}

	if strings.Contains(err.Error(), "webmasters") || strings.Contains(err.Error(), "http://") {
		t.Errorf("error carries the request URL: %v", err)
	}
}

func TestRead_CanceledContext(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := env.client(t).ListProperties(ctx)
	if !errors.Is(err, context.Canceled) || errors.As(err, new(searchconsole.UnreachableError)) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestErrorMessageNeverContainsBody(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()

			env := newTestEnv(t)
			env.fake.override = func(w http.ResponseWriter, _ *http.Request, rt string) bool {
				if rt != routeSitemaps {
					return false
				}

				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":{"code":`+strconv.Itoa(status)+`,"message":"`+testSecretBody+`"}}`)

				return true
			}

			_, err := env.client(t).ListSitemaps(context.Background(), testProperty, "")
			if err == nil {
				t.Fatal("err = nil, want an error")
			}

			for _, s := range []string{testSecretBody, env.fake.srv.URL, "webmasters"} {
				if strings.Contains(err.Error(), s) {
					t.Errorf("error text %q leaks %q", err, s)
				}
			}
		})
	}
}
