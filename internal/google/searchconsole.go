package google

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/api/googleapi"
	gsc "google.golang.org/api/searchconsole/v1"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

const (
	// defaultRetryAfter is used when Google sends 429 without Retry-After.
	defaultRetryAfter = 30 * time.Second
	// retryAfterHeader carries Google's back-off hint on 429.
	retryAfterHeader = "Retry-After"
	// statusNoResponse is the status reported for a call that got no HTTP
	// response.
	statusNoResponse = 0
	// inspectionLanguage is the language of the issue messages Google returns.
	inspectionLanguage = "en-US"

	// Search Console API operation names, used in errors and as the metrics
	// method label.
	opListProperties = "list properties"
	opAddProperty    = "add property"
	opDeleteProperty = "delete property"
	opQueryAnalytics = "query analytics"
	opInspectURL     = "inspect url"
	opListSitemaps   = "list sitemaps"
	opSubmitSitemap  = "submit sitemap"
	opDeleteSitemap  = "delete sitemap"
)

// CallHook observes one Search Console API call: its method (the operation
// name), HTTP status (0 without a response) and duration. ctx is the caller's.
type CallHook func(ctx context.Context, method string, code int, d time.Duration)

// apiClient implements searchconsole.Client for one user.
type apiClient struct {
	svc *gsc.Service
	// onCall observes every Search Console API call; nil disables it.
	onCall CallHook
	// tokens is the client's token source, refreshed on a Search Console API 401.
	tokens *clientTokenSource
}

var _ searchconsole.Client = (*apiClient)(nil)

// ListProperties lists every property the user can see; Google answers them
// in one page.
func (c *apiClient) ListProperties(ctx context.Context) ([]searchconsole.Property, error) {
	resp, err := retryRead(ctx, c, opListProperties, func() (*gsc.SitesListResponse, error) {
		return c.svc.Sites.List().Context(ctx).Do()
	})
	if err != nil {
		return nil, err
	}

	out := make([]searchconsole.Property, 0, len(resp.SiteEntry))

	for _, s := range resp.SiteEntry {
		if s == nil {
			continue
		}

		p := searchconsole.Property{ID: s.SiteUrl, Permission: s.PermissionLevel}
		if s.PlatformProperty != nil {
			p.Platform, p.Handle = s.PlatformProperty.Platform, s.PlatformProperty.Handle
		}

		out = append(out, p)
	}

	return out, nil
}

// AddProperty adds a property to the user's list. Adding one twice changes
// nothing, so a 5xx is retried like a read's.
func (c *apiClient) AddProperty(ctx context.Context, property string) error {
	_, err := retryRead(ctx, c, opAddProperty, func() (struct{}, error) {
		return struct{}{}, c.svc.Sites.Add(property).Context(ctx).Do()
	})

	return err
}

// DeleteProperty removes a property from the user's list. It is never repeated
// after a 5xx: the first try may have applied, and the second would answer 404.
func (c *apiClient) DeleteProperty(ctx context.Context, property string) error {
	_, err := authed(ctx, c, opDeleteProperty, func() (struct{}, error) {
		return struct{}{}, c.svc.Sites.Delete(property).Context(ctx).Do()
	})

	return mapError(opDeleteProperty, err)
}

// QueryAnalytics runs one searchAnalytics.query. Google may leave rows out: it
// returns the top ones and hides rare queries.
func (c *apiClient) QueryAnalytics(ctx context.Context, property string, q searchconsole.AnalyticsQuery) (searchconsole.AnalyticsResult, error) {
	req := &gsc.SearchAnalyticsQueryRequest{
		StartDate: q.StartDate, EndDate: q.EndDate, Dimensions: q.Dimensions,
		Type: q.Type, Scope: q.Scope, DataState: q.DataState, AggregationType: q.Aggregation,
		RowLimit: int64(q.Limit), StartRow: int64(q.Offset),
	}

	if len(q.Filters) > 0 {
		group := &gsc.ApiDimensionFilterGroup{Filters: make([]*gsc.ApiDimensionFilter, 0, len(q.Filters))}
		for _, f := range q.Filters {
			group.Filters = append(group.Filters, &gsc.ApiDimensionFilter{
				Dimension: f.Dimension, Operator: f.Operator, Expression: f.Expression,
			})
		}

		req.DimensionFilterGroups = []*gsc.ApiDimensionFilterGroup{group}
	}

	resp, err := retryRead(ctx, c, opQueryAnalytics, func() (*gsc.SearchAnalyticsQueryResponse, error) {
		return c.svc.Searchanalytics.Query(property, req).Context(ctx).Do()
	})
	if err != nil {
		return searchconsole.AnalyticsResult{}, err
	}

	out := searchconsole.AnalyticsResult{
		Rows: make([]searchconsole.AnalyticsRow, 0, len(resp.Rows)), Aggregation: resp.ResponseAggregationType,
	}
	if resp.Metadata != nil {
		out.FirstIncomplete = resp.Metadata.FirstIncompleteDate
		if out.FirstIncomplete == "" {
			out.FirstIncomplete = resp.Metadata.FirstIncompleteHour
		}
	}

	for _, r := range resp.Rows {
		if r != nil {
			out.Rows = append(out.Rows, searchconsole.AnalyticsRow{
				Keys: r.Keys, Clicks: r.Clicks, Impressions: r.Impressions, CTR: r.Ctr, Position: r.Position,
			})
		}
	}

	return out, nil
}

// InspectURL reads the index status of one URL. Google inspects the version in
// its index, never the live page.
func (c *apiClient) InspectURL(ctx context.Context, property, pageURL string) (searchconsole.Inspection, error) {
	resp, err := retryRead(ctx, c, opInspectURL, func() (*gsc.InspectUrlIndexResponse, error) {
		return c.svc.UrlInspection.Index.Inspect(&gsc.InspectUrlIndexRequest{
			InspectionUrl: pageURL, SiteUrl: property, LanguageCode: inspectionLanguage,
		}).Context(ctx).Do()
	})
	if err != nil {
		return searchconsole.Inspection{}, err
	}

	return fromInspection(resp.InspectionResult), nil
}

func fromInspection(r *gsc.UrlInspectionResult) searchconsole.Inspection {
	if r == nil {
		return searchconsole.Inspection{}
	}

	out := searchconsole.Inspection{Link: r.InspectionResultLink}

	if s := r.IndexStatusResult; s != nil {
		out.Verdict, out.CoverageState, out.RobotsTxtState = s.Verdict, s.CoverageState, s.RobotsTxtState
		out.IndexingState, out.PageFetchState = s.IndexingState, s.PageFetchState
		out.LastCrawlTime, out.CrawledAs = s.LastCrawlTime, s.CrawledAs
		out.GoogleCanonical, out.UserCanonical = s.GoogleCanonical, s.UserCanonical
		out.Sitemaps, out.ReferringURLs = s.Sitemap, s.ReferringUrls
	}

	if rr := r.RichResultsResult; rr != nil {
		out.RichResultsVerdict = rr.Verdict

		for _, d := range rr.DetectedItems {
			if d != nil {
				out.RichResults = append(out.RichResults, fromDetectedItems(d))
			}
		}
	}

	if amp := r.AmpResult; amp != nil {
		out.AMPVerdict = amp.Verdict

		for _, i := range amp.Issues {
			if i != nil {
				out.AMPIssues = append(out.AMPIssues, searchconsole.Issue{Severity: i.Severity, Message: i.IssueMessage})
			}
		}
	}

	return out
}

// fromDetectedItems maps one kind of rich result, with the issues of all its
// items: the same issue on several items is listed once.
func fromDetectedItems(d *gsc.DetectedItems) searchconsole.RichResult {
	out := searchconsole.RichResult{Type: d.RichResultType, Items: len(d.Items)}
	seen := map[searchconsole.Issue]struct{}{}

	for _, it := range d.Items {
		if it == nil {
			continue
		}

		for _, i := range it.Issues {
			if i == nil {
				continue
			}

			issue := searchconsole.Issue{Severity: i.Severity, Message: i.IssueMessage}
			if _, dup := seen[issue]; !dup {
				seen[issue] = struct{}{}

				out.Issues = append(out.Issues, issue)
			}
		}
	}

	return out
}

// ListSitemaps lists the sitemaps submitted for a property, or those inside
// one sitemap index.
func (c *apiClient) ListSitemaps(ctx context.Context, property, index string) ([]searchconsole.Sitemap, error) {
	resp, err := retryRead(ctx, c, opListSitemaps, func() (*gsc.SitemapsListResponse, error) {
		call := c.svc.Sitemaps.List(property).Context(ctx)
		if index != "" {
			call = call.SitemapIndex(index)
		}

		return call.Do()
	})
	if err != nil {
		return nil, err
	}

	out := make([]searchconsole.Sitemap, 0, len(resp.Sitemap))

	for _, s := range resp.Sitemap {
		if s != nil {
			out = append(out, fromSitemap(s))
		}
	}

	return out, nil
}

func fromSitemap(s *gsc.WmxSitemap) searchconsole.Sitemap {
	out := searchconsole.Sitemap{
		URL: s.Path, Type: s.Type, LastSubmitted: s.LastSubmitted, LastDownloaded: s.LastDownloaded,
		Pending: s.IsPending, Index: s.IsSitemapsIndex, Errors: s.Errors, Warnings: s.Warnings,
	}

	for _, c := range s.Contents {
		if c != nil {
			// Google also sends an "indexed" count, deprecated and always 0.
			out.Contents = append(out.Contents, searchconsole.SitemapContent{Type: c.Type, Submitted: c.Submitted})
		}
	}

	return out
}

// SubmitSitemap submits a sitemap. Submitting one twice only asks Google to
// read it again, so a 5xx is retried like a read's.
func (c *apiClient) SubmitSitemap(ctx context.Context, property, sitemap string) error {
	_, err := retryRead(ctx, c, opSubmitSitemap, func() (struct{}, error) {
		return struct{}{}, c.svc.Sitemaps.Submit(property, sitemap).Context(ctx).Do()
	})

	return err
}

// DeleteSitemap removes a sitemap from the report. It is never repeated after
// a 5xx: the first try may have applied, and the second would answer 404.
func (c *apiClient) DeleteSitemap(ctx context.Context, property, sitemap string) error {
	_, err := authed(ctx, c, opDeleteSitemap, func() (struct{}, error) {
		return struct{}{}, c.svc.Sitemaps.Delete(property, sitemap).Context(ctx).Do()
	})

	return mapError(opDeleteSitemap, err)
}

// retryRead runs a read, or a write that is harmless to repeat, retrying it once on a Google 5xx.
// Each attempt is observed separately.
func retryRead[T any](ctx context.Context, c *apiClient, op string, call func() (T, error)) (T, error) {
	v, err := authed(ctx, c, op, call)

	var gerr *googleapi.Error
	if errors.As(err, &gerr) && gerr.Code >= http.StatusInternalServerError && ctx.Err() == nil {
		v, err = authed(ctx, c, op, call)
	}

	if err != nil {
		var zero T
		return zero, mapError(op, err)
	}

	return v, nil
}

// authed runs one Search Console API call and, when Google answers 401, refreshes
// the user's token and runs the call once more. A revoked grant makes that
// refresh fail with invalid_grant, which deletes the user, so the user's data
// goes the next time they use the connector after revoking access. Google
// applies nothing on a 401, so repeating a write here cannot apply it twice.
// A second 401 is returned as is: the grant may still be live.
func authed[T any](ctx context.Context, c *apiClient, op string, call func() (T, error)) (T, error) {
	v, err := observe(ctx, c, op, call)
	if callStatus(err) != http.StatusUnauthorized || c.tokens == nil || ctx.Err() != nil {
		return v, err
	}

	if ferr := c.tokens.forceRefresh(); ferr != nil {
		var zero T
		return zero, ferr
	}

	return observe(ctx, c, op, call)
}

// observe runs one Search Console API call and reports its method, HTTP status and
// duration to c.onCall.
func observe[T any](ctx context.Context, c *apiClient, method string, call func() (T, error)) (T, error) {
	start := time.Now()

	v, err := call()
	if c.onCall != nil {
		c.onCall(ctx, method, callStatus(err), time.Since(start))
	}

	return v, err
}

// callStatus is the HTTP status of a finished call: Google's code on an API
// error, 0 when no response arrived (transport error, token refresh failure).
// The generated client turns every non-2xx answer into a *googleapi.Error, so a
// nil error means 200.
func callStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}

	if gerr, ok := errors.AsType[*googleapi.Error](err); ok {
		return gerr.Code
	}

	return statusNoResponse
}

// mapError converts a Search Console API error to the searchconsole errors. Messages
// never carry Google's response body or the request URL, which holds
// the property.
func mapError(op string, err error) error {
	if err == nil {
		return nil
	}

	if errors.Is(err, searchconsole.ErrUpstreamAuth) {
		return searchconsole.ErrUpstreamAuth
	}

	if gerr, ok := errors.AsType[*googleapi.Error](err); ok {
		return mapStatus(op, gerr)
	}

	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("search console %s: %w", op, context.Canceled)
	}

	if cause := transportCause(err); cause != nil {
		return searchconsole.UnreachableError{Op: op, Err: cause}
	}

	if uerr, ok := errors.AsType[*url.Error](err); ok {
		return fmt.Errorf("search console %s: %w", op, uerr.Err)
	}

	return fmt.Errorf("search console %s: %w", op, err)
}

// mapStatus converts an HTTP error answer of Google.
func mapStatus(op string, gerr *googleapi.Error) error {
	reasons := errorReasons(gerr)

	switch gerr.Code {
	case http.StatusUnauthorized:
		return searchconsole.ErrUpstreamAuth
	case http.StatusNotFound:
		return searchconsole.ErrNotFound
	case http.StatusBadRequest:
		return fmt.Errorf("search console %s: google returned HTTP %d: %w", op, gerr.Code, searchconsole.ErrInvalidArgument)
	case http.StatusTooManyRequests, http.StatusForbidden:
		// Google reports a spent quota with either status.
		switch {
		case hasReason(reasons, quotaReasons):
			return searchconsole.ErrQuotaExceeded
		case gerr.Code == http.StatusTooManyRequests, hasReason(reasons, rateReasons):
			return searchconsole.RateLimitedError{RetryAfter: retryAfter(gerr.Header)}
		case !hasReason(reasons, setupReasons):
			return searchconsole.ErrNoAccess
		}
	}

	return searchconsole.UpstreamStatusError{Op: op, Status: gerr.Code}
}

// Error reasons of Google's 403 and 429 answers, by what they mean here.
var (
	// quotaReasons are a spent quota: waiting a few seconds does not help.
	quotaReasons = []string{"quotaExceeded", "dailyLimitExceeded"}
	// rateReasons are a short-term rate limit.
	rateReasons = []string{"rateLimitExceeded", "userRateLimitExceeded", "RATE_LIMIT_EXCEEDED"}
	// setupReasons are the operator's mistake (API not enabled in the Google
	// Cloud project, scope missing), not the user's rights on a property.
	setupReasons = []string{
		"accessNotConfigured", "SERVICE_DISABLED", "insufficientPermissions", "ACCESS_TOKEN_SCOPE_INSUFFICIENT",
	}
)

func hasReason(got, want []string) bool {
	return slices.ContainsFunc(got, func(r string) bool { return slices.Contains(want, r) })
}

// errorReasons collects the reasons of an error answer from both of Google's
// formats: the error items, and the details of google.rpc.ErrorInfo.
func errorReasons(gerr *googleapi.Error) []string {
	var out []string

	for _, item := range gerr.Errors {
		out = append(out, item.Reason)
	}

	var body struct {
		Error struct {
			Details []struct {
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}

	if json.Unmarshal([]byte(gerr.Body), &body) == nil {
		for _, d := range body.Error.Details {
			out = append(out, d.Reason)
		}
	}

	return out
}

// errNoAnswer stands for a call that timed out or whose connection dropped
// before Google answered.
var errNoAnswer = errors.New("no answer before the connection closed or timed out")

// transportCause returns the reason a call got no answer from Google: a
// network failure, or a token refresh refused at shutdown (the call never
// left, and a retry reaches the next process). It is nil when err is
// something else. The result never wraps a *url.Error, whose text holds the
// request URL.
func transportCause(err error) error {
	var (
		dnsErr *net.DNSError
		opErr  *net.OpError
		uerr   *url.Error
	)
	switch {
	case errors.Is(err, ErrShuttingDown):
		return ErrShuttingDown
	case errors.As(err, &dnsErr):
		return dnsErr
	case errors.As(err, &opErr):
		return opErr
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: %w", errNoAnswer, context.DeadlineExceeded)
	case errors.As(err, &uerr) && (uerr.Timeout() || errors.Is(uerr.Err, io.EOF) || errors.Is(uerr.Err, io.ErrUnexpectedEOF)):
		return errNoAnswer
	}

	return nil
}

// retryAfter parses Retry-After as seconds or an HTTP date.
func retryAfter(h http.Header) time.Duration {
	v := strings.TrimSpace(h.Get(retryAfterHeader))
	if v == "" {
		return defaultRetryAfter
	}

	if s, err := strconv.Atoi(v); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}

	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}

	return defaultRetryAfter
}
