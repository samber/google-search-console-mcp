package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/samber/google-search-console-mcp/internal/limits"
	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

const (
	// successContentBlocks is the text blocks of a successful result: the
	// serialized structured output only.
	successContentBlocks = 1

	testUserID = "user-1"
	testToken  = "good-token"
	// testMetadataURL is what the 401 header must point to.
	testMetadataURL = "https://mcp.example.com/.well-known/oauth-protected-resource"

	// Properties of the fake account.
	testDomain   = "sc-domain:example.com"
	testPrefix   = "https://www.example.com/"
	testPlatform = "sc-creator-profile:youtube/ada"
	// testPage and testSitemap belong to testDomain.
	testPage    = "https://www.example.com/pricing"
	testSitemap = "https://www.example.com/sitemap.xml"

	// Tools the tests name often.
	toolListProperties   = "list_properties"
	toolQueryAnalytics   = "query_search_analytics"
	toolCompareAnalytics = "compare_search_analytics"
	toolFindOverlaps     = "find_query_overlaps"
	toolListSitemaps     = "list_sitemaps"

	// Argument names, matching the JSON schema property names.
	argProperty    = "property"
	argProperties  = "properties"
	argURLs        = "urls"
	argSitemaps    = "sitemaps"
	argDimensions  = "dimensions"
	argFilters     = "filters"
	argLimit       = "limit"
	argValue       = "value"
	argStartDate   = "start_date"
	argSearchType  = "search_type"
	argEndDate     = "end_date"
	argDataState   = "data_state"
	argDimension   = "dimension"
	argOperator    = "operator"
	argAggregation = "aggregation"
	argOrderBy     = "order_by"
	argShow        = "show"
	argCompareWith = "compare_with"

	// Methods of the fake client, as setErr and callsOf name them.
	methodList          = "ListProperties"
	methodAdd           = "AddProperty"
	methodDelete        = "DeleteProperty"
	methodQuery         = "QueryAnalytics"
	methodInspect       = "InspectURL"
	methodSitemaps      = "ListSitemaps"
	methodSubmit        = "SubmitSitemap"
	methodDeleteSitemap = "DeleteSitemap"

	// keyStatus is the log and metric label key holding the call outcome.
	keyStatus = "status"
)

// testNow is the clock of the harness: 02:00 UTC on 27 December is still the
// 26th in Google's days (UTC-8), so the newest final day is the 23rd.
var testNow = time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)

// queryArgs is the smallest valid query_search_analytics call.
func queryArgs() map[string]any { return map[string]any{argProperty: testDomain} }

// fakeClient is an in-memory searchconsole.Client.
type fakeClient struct {
	mu    sync.Mutex
	calls []string
	// errs is the error forced for a method, itemErrs for one id.
	errs, itemErrs map[string]error
	// before runs at the start of a call that takes an id; nil does nothing.
	before func(id string)
	// ids are the ids the write methods and InspectURL received, in order.
	ids        []string
	queries    []searchconsole.AnalyticsQuery
	properties []searchconsole.Property
	inspection searchconsole.Inspection
	sitemaps   []searchconsole.Sitemap
	// analytics answers a query; nil answers one row.
	analytics func(q searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult
}

func newFakeClient() *fakeClient {
	return &fakeClient{
		errs: map[string]error{}, itemErrs: map[string]error{},
		properties: []searchconsole.Property{
			{ID: testDomain, Permission: "siteOwner"},
			{ID: testPrefix, Permission: "siteUnverifiedUser"},
			{ID: testPlatform, Permission: "siteFullUser", Platform: "YOUTUBE", Handle: "@ada"},
		},
		inspection: searchconsole.Inspection{Verdict: "PASS", CoverageState: "Submitted and indexed"},
		sitemaps:   []searchconsole.Sitemap{{URL: testSitemap, Type: "sitemap"}},
	}
}

// record notes a call and returns the error forced for it, if any.
func (f *fakeClient) record(method, id string) error {
	if f.before != nil {
		f.before(id)
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, method)

	if id != "" {
		f.ids = append(f.ids, id)
	}

	if err := f.itemErrs[id]; err != nil {
		return err
	}

	return f.errs[method]
}

func (f *fakeClient) setErr(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.errs[method] = err
}

func (f *fakeClient) setItemErr(id string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.itemErrs[id] = err
}

func (f *fakeClient) callsOf(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	n := 0

	for _, c := range f.calls {
		if c == method {
			n++
		}
	}

	return n
}

// sentIDs are the ids Google received, sorted: a batch runs them in parallel.
func (f *fakeClient) sentIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Sorted(slices.Values(f.ids))
}

func (f *fakeClient) sentQueries() []searchconsole.AnalyticsQuery {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.queries)
}

func (f *fakeClient) ListProperties(context.Context) ([]searchconsole.Property, error) {
	return slices.Clone(f.properties), f.record(methodList, "")
}

func (f *fakeClient) AddProperty(_ context.Context, property string) error {
	return f.record(methodAdd, property)
}

func (f *fakeClient) DeleteProperty(_ context.Context, property string) error {
	return f.record(methodDelete, property)
}

func (f *fakeClient) QueryAnalytics(_ context.Context, _ string, q searchconsole.AnalyticsQuery) (searchconsole.AnalyticsResult, error) {
	if err := f.record(methodQuery, ""); err != nil {
		return searchconsole.AnalyticsResult{}, err
	}

	f.mu.Lock()
	f.queries = append(f.queries, q)
	answer := f.analytics
	f.mu.Unlock()

	if answer != nil {
		return answer(q), nil
	}

	return searchconsole.AnalyticsResult{Rows: []searchconsole.AnalyticsRow{{Clicks: 1, Impressions: 10, CTR: 0.1, Position: 3}}}, nil
}

func (f *fakeClient) InspectURL(_ context.Context, _, pageURL string) (searchconsole.Inspection, error) {
	return f.inspection, f.record(methodInspect, pageURL)
}

func (f *fakeClient) ListSitemaps(context.Context, string, string) ([]searchconsole.Sitemap, error) {
	return slices.Clone(f.sitemaps), f.record(methodSitemaps, "")
}

func (f *fakeClient) SubmitSitemap(_ context.Context, _, sitemap string) error {
	return f.record(methodSubmit, sitemap)
}

func (f *fakeClient) DeleteSitemap(_ context.Context, _, sitemap string) error {
	return f.record(methodDeleteSitemap, sitemap)
}

type fakeFactory struct {
	client *fakeClient
	mu     sync.Mutex
	err    error
}

func (f *fakeFactory) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.err = err
}

func (f *fakeFactory) SearchConsole(_ context.Context, userID string) (searchconsole.Client, error) {
	f.mu.Lock()
	err := f.err
	f.mu.Unlock()

	if err != nil {
		return nil, err
	}

	if userID != testUserID {
		return nil, fmt.Errorf("unexpected user %q", userID)
	}

	return f.client, nil
}

type fakeToucher struct {
	mu      sync.Mutex
	touched []string
}

func (f *fakeToucher) ids() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.touched)
}

func (f *fakeToucher) TouchUser(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.touched = append(f.touched, id)

	return nil
}

// mcpauthUserIDKey is the TokenInfo.Extra key mcpauth's verifier writes and
// mcpauth.UserID reads; the package does not export it.
const mcpauthUserIDKey = "mcpauth.user_id"

// fakeVerifier accepts testToken only, with the user id where mcpauth.UserID reads it.
func fakeVerifier(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	if token != testToken {
		return nil, fmt.Errorf("%w: unknown token", auth.ErrInvalidToken)
	}

	return &auth.TokenInfo{
		Scopes:     []string{"search_console"},
		Expiration: time.Now().Add(time.Hour),
		UserID:     testUserID,
		Extra:      map[string]any{mcpauthUserIDKey: testUserID},
	}, nil
}

type harness struct {
	t       *testing.T
	client  *fakeClient
	factory *fakeFactory
	toucher *fakeToucher
	srv     *httptest.Server
	session *mcp.ClientSession
}

type harnessOption func(*Deps)

func newHarness(t *testing.T, opts ...harnessOption) *harness {
	t.Helper()
	return newHarnessWrapped(t, nil, opts...)
}

// newHarnessWrapped is newHarness with wrap applied around the handler.
func newHarnessWrapped(t *testing.T, wrap func(http.Handler) http.Handler, opts ...harnessOption) *harness {
	t.Helper()
	h := &harness{t: t, client: newFakeClient(), toucher: &fakeToucher{}}
	h.factory = &fakeFactory{client: h.client}

	deps := Deps{
		SearchConsole:       h.factory,
		Store:               h.toucher,
		Limiter:             limits.New(1000, 1000),
		Verifier:            fakeVerifier,
		ResourceMetadataURL: testMetadataURL,
		Version:             "test",
		now:                 func() time.Time { return testNow },
	}
	for _, o := range opts {
		o(&deps)
	}

	handler := NewHandler(deps)
	if wrap != nil {
		handler = wrap(handler)
	}

	h.srv = httptest.NewServer(handler)
	t.Cleanup(h.srv.Close)
	h.session = h.connect("")

	return h
}

// bearerTransport adds the test bearer token to every request.
type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)

	return http.DefaultTransport.RoundTrip(r)
}

func (h *harness) connect(version string) *mcp.ClientSession {
	h.t.Helper()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint:             h.srv.URL,
		HTTPClient:           &http.Client{Transport: bearerTransport{token: testToken}},
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}

	cs, err := client.Connect(context.Background(), transport, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		h.t.Fatalf("Connect(%q): %v", version, err)
	}

	h.t.Cleanup(func() {
		if err := cs.Close(); err != nil {
			h.t.Logf("close session: %v", err)
		}
	})

	return cs
}

// call runs a tool and returns its result; protocol errors fail the test.
func (h *harness) call(name string, args any) *mcp.CallToolResult {
	h.t.Helper()

	res, err := h.session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		h.t.Fatalf("CallTool(%s): %v", name, err)
	}

	return res
}

// ok runs a tool, requires success and decodes its structured output.
func (h *harness) ok(name string, args, out any) *mcp.CallToolResult {
	h.t.Helper()

	res := h.call(name, args)
	if res.IsError {
		h.t.Fatalf("%s: tool error %q", name, resultText(res))
	}

	requireSerializedOutput(h.t, name, res)

	if out != nil {
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			h.t.Fatalf("marshal structured content: %v", err)
		}

		if err := json.Unmarshal(raw, out); err != nil {
			h.t.Fatalf("decode %s output %s: %v", name, raw, err)
		}
	}

	return res
}

// fail runs a tool and requires a tool error with exactly want.
func (h *harness) fail(name string, args any, want string) {
	h.t.Helper()

	res := h.call(name, args)
	if !res.IsError {
		h.t.Fatalf("%s: IsError = false, want %q", name, want)
	}

	if got := resultText(res); got != want {
		h.t.Fatalf("%s: error = %q, want %q", name, got, want)
	}
}

func resultText(res *mcp.CallToolResult) string {
	var parts []string

	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}

	return strings.Join(parts, "\n")
}

// contentJSON returns the text block of a successful result: the serialized
// structured output.
func contentJSON(res *mcp.CallToolResult) string {
	if len(res.Content) == 0 {
		return ""
	}

	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		return ""
	}

	return tc.Text
}

// requireSerializedOutput fails unless a successful result carries exactly one
// text block holding the JSON of its structured content, the only part of a
// result some clients hand to the model.
func requireSerializedOutput(t *testing.T, name string, res *mcp.CallToolResult) {
	t.Helper()

	if len(res.Content) != successContentBlocks {
		t.Fatalf("%s: %d content blocks, want %d", name, len(res.Content), successContentBlocks)
	}

	var fromText, fromStructured any
	if err := json.Unmarshal([]byte(contentJSON(res)), &fromText); err != nil {
		t.Fatalf("%s: content JSON %q: %v", name, contentJSON(res), err)
	}

	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("%s: marshal structured content: %v", name, err)
	}

	if err := json.Unmarshal(raw, &fromStructured); err != nil {
		t.Fatalf("%s: decode structured content %s: %v", name, raw, err)
	}

	if !reflect.DeepEqual(fromText, fromStructured) {
		t.Errorf("%s: content JSON %s differs from structured content %s", name, contentJSON(res), raw)
	}
}
