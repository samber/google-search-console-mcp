package google

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/samber/google-search-console-mcp/internal/crypto"
	"github.com/samber/google-search-console-mcp/internal/store"
)

// Shared test fixtures; each names a value reused across several test files.
const (
	// testAccessTokenNew is the access token the fake token endpoint issues on refresh.
	testAccessTokenNew = "access-new"
	// testRefreshToken is the refresh token seeded for the test user.
	testRefreshToken = "refresh-1"
	// testProperty is the property the fake serves.
	testProperty = "sc-domain:example.com"
	// testSitemap is the sitemap the fake serves.
	testSitemap = "https://example.com/sitemap.xml"
	// testPage is the page the fake inspects.
	testPage = "https://example.com/pricing"
	// testUserAgent is the User-Agent the test Upstream sends to Google.
	testUserAgent = "google-search-console-mcp/v9.9.9-test"
)

// Route keys used by fakeGoogle to count and override requests.
const (
	routeSites         = "sites"
	routeAddSite       = "addSite"
	routeDeleteSite    = "deleteSite"
	routeQuery         = "query"
	routeInspect       = "inspect"
	routeSitemaps      = "sitemaps"
	routeSubmitSitemap = "submitSitemap"
	routeDeleteSitemap = "deleteSitemap"
	routeToken         = "token"
	routeRevoke        = "revoke"
)

// fakeGoogle serves the Search Console API, the OAuth token endpoint and the revoke
// endpoint on one httptest server.
type fakeGoogle struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	hits      map[string]int
	lastQuery map[string]string // route -> raw query of the last request
	lastBody  map[string][]byte // route -> body of the last request
	lastAuth  map[string]string // route -> Authorization header of the last request
	lastUA    map[string]string // route -> User-Agent header of the last request
	lastPath  map[string]string // route -> escaped path of the last request

	tokenHits   atomic.Int32
	tokenDelay  time.Duration
	tokenError  string // OAuth error code returned by the token endpoint, "" for success
	newAccess   string // access token returned by refresh and code grants
	newRefresh  string // refresh token returned, "" to omit it
	revokeCode  int    // status returned by the revoke endpoint, 0 for 200
	revokedForm []string
	// onToken, when set, runs before the token endpoint answers.
	onToken func()

	// override, when set, may answer a request itself and return true.
	override func(w http.ResponseWriter, r *http.Request, route string) bool
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	f := &fakeGoogle{
		t:         t,
		hits:      map[string]int{},
		lastQuery: map[string]string{},
		lastBody:  map[string][]byte{},
		lastAuth:  map[string]string{},
		lastUA:    map[string]string{},
		lastPath:  map[string]string{},
		newAccess: testAccessTokenNew,
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)

	return f
}

func (f *fakeGoogle) count(route string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.hits[route]
}

// userAgent returns the User-Agent header of the last request on route.
func (f *fakeGoogle) userAgent(route string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.lastUA[route]
}

func (f *fakeGoogle) last(route string) (query string, body []byte, auth, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.lastQuery[route], f.lastBody[route], f.lastAuth[route], f.lastPath[route]
}

// Paths of the fake, property and sitemap ids escaped as one segment each.
const (
	pathSites    = "/webmasters/v3/sites"
	pathProperty = pathSites + "/sc-domain%3Aexample.com"
	pathSitemaps = pathProperty + "/sitemaps"
	pathSitemap  = pathSitemaps + "/https%3A%2F%2Fexample.com%2Fsitemap.xml"
)

// routes maps "METHOD path" to the route it serves. The escaped path is
// matched: an id that Google would read as several segments has no route.
var routes = map[string]string{
	"POST /token":  routeToken,
	"POST /revoke": routeRevoke,

	"GET " + pathSites:                                routeSites,
	"PUT " + pathProperty:                             routeAddSite,
	"DELETE " + pathProperty:                          routeDeleteSite,
	"POST " + pathProperty + "/searchAnalytics/query": routeQuery,
	"GET " + pathSitemaps:                             routeSitemaps,
	"PUT " + pathSitemap:                              routeSubmitSitemap,
	"DELETE " + pathSitemap:                           routeDeleteSitemap,
	"POST /v1/urlInspection/index:inspect":            routeInspect,
}

func route(r *http.Request) string { return routes[r.Method+" "+r.URL.EscapedPath()] }

// record stores the request for later assertions and returns the current override.
func (f *fakeGoogle) record(rt string, r *http.Request, body []byte) func(http.ResponseWriter, *http.Request, string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.hits[rt]++
	f.lastQuery[rt] = r.URL.RawQuery
	f.lastBody[rt] = body
	f.lastAuth[rt] = r.Header.Get("Authorization")
	f.lastUA[rt] = r.Header.Get("User-Agent")
	f.lastPath[rt] = r.URL.EscapedPath()

	return f.override
}

func (f *fakeGoogle) serve(w http.ResponseWriter, r *http.Request) {
	rt := route(r)

	body, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Errorf("read body: %v", err)
	}

	override := f.record(rt, r, body)

	if override != nil && override(w, r, rt) {
		return
	}

	switch rt {
	case routeToken:
		f.serveToken(w)
	case routeRevoke:
		f.serveRevoke(w, body)
	case routeSites:
		f.write(w, sitesAnswer)
	case routeQuery:
		f.write(w, queryAnswer)
	case routeInspect:
		f.write(w, inspectAnswer)
	case routeSitemaps:
		f.write(w, sitemapsAnswer)
	case routeAddSite, routeDeleteSite, routeSubmitSitemap, routeDeleteSitemap:
		// Google answers these writes with an empty 204.
		w.WriteHeader(http.StatusNoContent)
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.EscapedPath())
		w.WriteHeader(http.StatusNotImplemented)
	}
}

// Answers of the fake, in the shape of Google's reference.
const (
	sitesAnswer = `{"siteEntry":[
		{"siteUrl":"sc-domain:example.com","permissionLevel":"siteOwner"},
		{"siteUrl":"sc-creator-profile:youtube/ada","permissionLevel":"siteFullUser","platformProperty":{"platform":"YOUTUBE","handle":"@ada"}}]}`
	queryAnswer = `{"responseAggregationType":"byPage","metadata":{"firstIncompleteDate":"2026-12-24"},
		"rows":[{"keys":["go generics","https://example.com/"],"clicks":12,"impressions":340,"ctr":0.0352941,"position":4.25}]}`
	inspectAnswer = `{"inspectionResult":{"inspectionResultLink":"https://search.google.com/search-console/inspect?x=1",
		"indexStatusResult":{"verdict":"PASS","coverageState":"Submitted and indexed","robotsTxtState":"ALLOWED",
			"indexingState":"INDEXING_ALLOWED","pageFetchState":"SUCCESSFUL","lastCrawlTime":"2026-12-20T10:00:00Z",
			"crawledAs":"MOBILE","googleCanonical":"https://example.com/pricing","userCanonical":"https://example.com/pricing",
			"sitemap":["https://example.com/sitemap.xml"],"referringUrls":["https://example.com/"]},
		"richResultsResult":{"verdict":"FAIL","detectedItems":[{"richResultType":"FAQ","items":[
			{"name":"a","issues":[{"issueMessage":"Missing field","severity":"ERROR"}]},
			{"name":"b","issues":[{"issueMessage":"Missing field","severity":"ERROR"}]}]}]},
		"ampResult":{"verdict":"FAIL","issues":[{"issueMessage":"Bad AMP tag","severity":"WARNING"}]}}}`
	sitemapsAnswer = `{"sitemap":[{"path":"https://example.com/sitemap.xml","type":"sitemap","isPending":false,
		"isSitemapsIndex":true,"lastSubmitted":"2026-12-01T00:00:00Z","lastDownloaded":"2026-12-02T00:00:00Z",
		"errors":"1","warnings":"2","contents":[{"type":"web","submitted":"120","indexed":"0"}]}]}`
)

// serveRevoke records the revoke form and answers with the configured status code.
func (f *fakeGoogle) serveRevoke(w http.ResponseWriter, body []byte) {
	f.mu.Lock()
	f.revokedForm = append(f.revokedForm, string(body))
	code := f.revokeCode
	f.mu.Unlock()

	if code == 0 {
		code = http.StatusOK
	}

	w.WriteHeader(code)
}

func (f *fakeGoogle) serveToken(w http.ResponseWriter) {
	f.tokenHits.Add(1)

	if f.tokenDelay > 0 {
		time.Sleep(f.tokenDelay)
	}

	f.mu.Lock()
	tokErr, access, refresh, hook := f.tokenError, f.newAccess, f.newRefresh, f.onToken
	f.mu.Unlock()

	if hook != nil {
		hook()
	}

	if tokErr != "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		f.write(w, `{"error":"`+tokErr+`","error_description":"secret detail"}`)

		return
	}

	resp := map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": 3600}
	if refresh != "" {
		resp["refresh_token"] = refresh
	}

	f.json(w, resp)
}

func (f *fakeGoogle) json(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")

	if err := json.NewEncoder(w).Encode(v); err != nil {
		f.t.Errorf("encode: %v", err)
	}
}

func (f *fakeGoogle) write(w http.ResponseWriter, s string) {
	w.Header().Set("Content-Type", "application/json")

	if _, err := io.WriteString(w, s); err != nil {
		f.t.Errorf("write: %v", err)
	}
}

// testEnv is an Upstream wired to a fakeGoogle and a temp store holding one
// user with a valid access token.
type testEnv struct {
	up     *Upstream
	fake   *fakeGoogle
	st     *store.Store
	userID string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()

	return newDrainingTestEnv(t, nil)
}

// newDrainingTestEnv is newTestEnv with an Upstream that starts no token
// refresh once draining is closed.
func newDrainingTestEnv(t *testing.T, draining <-chan struct{}) *testEnv {
	t.Helper()

	ctx := context.Background()
	f := newFakeGoogle(t)

	keys, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	kr, err := crypto.ParseKeyring(keys)
	if err != nil {
		t.Fatalf("ParseKeyring: %v", err)
	}

	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), kr)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})

	u, err := st.UpsertUser(ctx, "sub-1", "user@example.com")
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}

	if err := st.SaveGoogleToken(ctx, u.ID, store.GoogleToken{
		RefreshToken: testRefreshToken, AccessToken: "access-1", Expiry: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("SaveGoogleToken: %v", err)
	}

	up := NewUpstream(UpstreamConfig{
		ClientID:     "client-id",
		ClientSecret: "client-secret",
		RedirectURL:  "https://mcp.example.com/oauth/google/callback",
		Endpoint: oauth2.Endpoint{
			AuthURL:   f.srv.URL + "/auth",
			TokenURL:  f.srv.URL + "/token",
			AuthStyle: oauth2.AuthStyleInParams,
		},
		SearchConsoleBaseURL: f.srv.URL + "/",
		RevokeURL:            f.srv.URL + "/revoke",
		UserAgent:            testUserAgent,
		Draining:             draining,
	}, st, f.srv.Client())

	return &testEnv{up: up, fake: f, st: st, userID: u.ID}
}

// expireToken replaces the stored token with an expired one.
func (e *testEnv) expireToken(t *testing.T) {
	t.Helper()

	if err := e.st.SaveGoogleToken(context.Background(), e.userID, store.GoogleToken{
		RefreshToken: testRefreshToken, AccessToken: "access-old", Expiry: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("SaveGoogleToken: %v", err)
	}
}
