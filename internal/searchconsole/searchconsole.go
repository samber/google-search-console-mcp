// Package searchconsole is the Search Console model of the server: properties,
// search performance rows, URL inspections and sitemaps, the Client interface
// the tools call, and its typed errors. It knows nothing of HTTP or OAuth.
package searchconsole

import (
	"context"
	"net/url"
	"regexp"
	"strings"
)

// Client reads and changes one user's Search Console account; *google.Upstream
// returns one per user.
type Client interface {
	// ListProperties lists every property the user can see.
	ListProperties(ctx context.Context) ([]Property, error)
	// AddProperty adds a property to the user's list, unverified until the user
	// proves ownership; adding it again is harmless.
	AddProperty(ctx context.Context, property string) error
	// DeleteProperty removes a property from the user's list.
	DeleteProperty(ctx context.Context, property string) error
	// QueryAnalytics runs one search performance query.
	QueryAnalytics(ctx context.Context, property string, q AnalyticsQuery) (AnalyticsResult, error)
	// InspectURL reads what Google's index holds about one URL.
	InspectURL(ctx context.Context, property, pageURL string) (Inspection, error)
	// ListSitemaps lists the sitemaps of a property, or those inside one
	// sitemap index when index is set.
	ListSitemaps(ctx context.Context, property, index string) ([]Sitemap, error)
	// SubmitSitemap submits a sitemap; submitting it again is harmless.
	SubmitSitemap(ctx context.Context, property, sitemap string) error
	// DeleteSitemap removes a sitemap from the Sitemaps report.
	DeleteSitemap(ctx context.Context, property, sitemap string) error
}

// MaxRows is the most rows Google returns for one analytics request.
const MaxRows = 25000

// DomainPrefix starts the id of a Domain property (sc-domain:example.com);
// every other web property is a URL prefix.
const DomainPrefix = "sc-domain:"

// platformPrefix starts the id of a platform property: a social profile, which
// has performance data only.
const platformPrefix = "sc-creator-profile:"

// Shapes of a property id. Google gets the id as one escaped path segment, so
// these keep the errors clear rather than the request safe.
var (
	domainRe   = regexp.MustCompile(`^sc-domain:[A-Za-z0-9.-]+$`)
	platformRe = regexp.MustCompile(`^sc-creator-profile:[^\s\x00-\x1f]+$`)
)

// maxPropertyLen bounds a property id; browsers and Google stop near 2,000.
const maxPropertyLen = 2048

// ValidProperty reports whether s looks like a property id: a Domain property,
// a URL-prefix property ending with a slash, or a platform property.
func ValidProperty(s string) bool {
	switch {
	case len(s) > maxPropertyLen:
		return false
	case domainRe.MatchString(s), platformRe.MatchString(s):
		return true
	}

	return validWebURL(s) && strings.HasSuffix(s, "/") && !strings.ContainsAny(s, "?#")
}

// IsPlatform reports whether s is a platform property, which has neither URLs
// to inspect nor sitemaps.
func IsPlatform(s string) bool { return strings.HasPrefix(s, platformPrefix) }

// IsDomain reports whether s is a Domain property.
func IsDomain(s string) bool { return strings.HasPrefix(s, DomainPrefix) }

// ValidURL reports whether s is an absolute http or https URL Google can take.
func ValidURL(s string) bool { return len(s) <= maxPropertyLen && validWebURL(s) }

func validWebURL(s string) bool {
	u, err := url.Parse(s)

	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

// Contains reports whether pageURL belongs to property: under the URL prefix,
// or on the domain or one of its subdomains.
func Contains(property, pageURL string) bool {
	u, err := url.Parse(pageURL)
	if err != nil {
		return false
	}

	domain, ok := strings.CutPrefix(property, DomainPrefix)
	if ok {
		host, domain := strings.ToLower(u.Hostname()), strings.ToLower(domain)

		return host == domain || strings.HasSuffix(host, "."+domain)
	}

	p, err := url.Parse(property)
	if err != nil {
		return false
	}

	path := u.EscapedPath()
	if path == "" {
		// https://example.com is the home page of https://example.com/.
		path = "/"
	}

	return u.Scheme == p.Scheme && strings.EqualFold(u.Host, p.Host) && strings.HasPrefix(path, p.EscapedPath())
}

// Property is a site or profile of the user's Search Console account.
type Property struct {
	ID string
	// Permission is Google's level: siteOwner, siteFullUser,
	// siteRestrictedUser or siteUnverifiedUser.
	Permission string
	// Platform and Handle are set for a platform property only.
	Platform, Handle string
}

// AnalyticsQuery is one search performance request, in Google's own values.
type AnalyticsQuery struct {
	// StartDate and EndDate are inclusive YYYY-MM-DD days, Pacific time.
	StartDate, EndDate string
	// Dimensions group the rows; none gives one row of totals.
	Dimensions []string
	Filters    []Filter
	// Type, Scope, DataState and Aggregation are optional: "" keeps Google's
	// default.
	Type, Scope, DataState, Aggregation string
	// Limit is 1 to MaxRows; Offset is the first row, from 0.
	Limit, Offset int
}

// Filter keeps the rows whose dimension matches; filters are combined with AND.
type Filter struct{ Dimension, Operator, Expression string }

// AnalyticsRow is the performance of one combination of dimension values.
type AnalyticsRow struct {
	// Keys follow AnalyticsQuery.Dimensions.
	Keys                               []string
	Clicks, Impressions, CTR, Position float64
}

// AnalyticsResult is the answer to an AnalyticsQuery.
type AnalyticsResult struct {
	Rows []AnalyticsRow
	// Aggregation is how Google counted: byPage or byProperty.
	Aggregation string
	// FirstIncomplete is the first day or hour whose data may still change,
	// "" when Google reports none.
	FirstIncomplete string
}

// Inspection is what Google's index holds about one URL. Empty fields are
// facts Google did not give.
type Inspection struct {
	Verdict, CoverageState, RobotsTxtState, IndexingState, PageFetchState string
	LastCrawlTime, CrawledAs                                              string
	GoogleCanonical, UserCanonical                                        string
	Sitemaps, ReferringURLs                                               []string
	// Link opens the inspection in Search Console.
	Link string
	// RichResultsVerdict is "" when the page has no rich result.
	RichResultsVerdict string
	RichResults        []RichResult
	// AMPVerdict is "" when the page is not an AMP page.
	AMPVerdict string
	AMPIssues  []Issue
}

// RichResult is one kind of rich result found on a page.
type RichResult struct {
	Type   string
	Items  int
	Issues []Issue
}

// Issue is a problem Google reports on a page.
type Issue struct{ Severity, Message string }

// Sitemap is a sitemap as listed in the Sitemaps report.
type Sitemap struct {
	URL, Type                     string
	LastSubmitted, LastDownloaded string
	Pending, Index                bool
	Errors, Warnings              int64
	Contents                      []SitemapContent
}

// SitemapContent counts the URLs of one kind that a sitemap submits.
type SitemapContent struct {
	Type      string
	Submitted int64
}
