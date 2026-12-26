package searchconsole

import (
	"errors"
	"fmt"
	"math"
	"time"
)

var (
	// ErrNotFound is returned when Google answers 404 for a property or a sitemap.
	ErrNotFound = errors.New("not found")
	// ErrUpstreamAuth is returned when the user's Google grant is revoked or
	// expired; callers answer HTTP 401 instead of a tool error.
	ErrUpstreamAuth = errors.New("google authorization is no longer valid")
	// ErrInvalidArgument is returned when Google rejects a request as
	// malformed (HTTP 400), e.g. an invalid regular expression.
	ErrInvalidArgument = errors.New("invalid argument")
	// ErrNoAccess is returned when Google refuses the property itself (HTTP
	// 403): the account does not have it, or its permission level is too low.
	ErrNoAccess = errors.New("no access to this property")
	// ErrQuotaExceeded is returned when Google's own Search Console quota is
	// spent: the load quota of analytics queries (counted over 10 minutes and
	// over a day) or the daily number of URL inspections of a property.
	ErrQuotaExceeded = errors.New("search console quota used up")
)

// RateLimitedError reports a Google 429 or a local rate-limit refusal.
// It uses a value receiver so errors.As works with a RateLimitedError target.
type RateLimitedError struct {
	RetryAfter time.Duration
}

func (e RateLimitedError) Error() string {
	// Round up so the caller never retries before the limit actually resets.
	return fmt.Sprintf("rate limited, retry after %ds", int64(math.Ceil(e.RetryAfter.Seconds())))
}

// UpstreamStatusError reports a Search Console API answer with an HTTP status that
// maps to no other error. It carries only the operation and the status, never
// Google's response body, so it is safe to show to the assistant.
type UpstreamStatusError struct {
	Op     string
	Status int
}

func (e UpstreamStatusError) Error() string {
	return fmt.Sprintf("search console %s: google returned HTTP %d", e.Op, e.Status)
}

// UnreachableError reports a Search Console API call that got no answer from Google:
// a timeout, a refused or dropped connection, a DNS failure, or a token
// refresh refused because the server is stopping. Err is the network-level
// cause or google.ErrShuttingDown, never the request URL.
type UnreachableError struct {
	Op  string
	Err error
}

func (e UnreachableError) Error() string {
	return fmt.Sprintf("search console %s: google unreachable: %v", e.Op, e.Err)
}

func (e UnreachableError) Unwrap() error { return e.Err }
