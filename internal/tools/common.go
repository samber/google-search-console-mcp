package tools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/samber/google-search-console-mcp/internal/mcpauth"
	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

// Response formats of the read tools that accept response_format.
const (
	formatConcise  = "concise"
	formatDetailed = "detailed"
)

// Per-item statuses of the batch tools.
const (
	itemOK         = "ok"
	itemError      = "error"
	itemNotStarted = "not_started"
)

// Examples shown in errors, so a model can correct itself.
const (
	domainExample = "sc-domain:example.com"
	prefixExample = "https://www.example.com/"
	// profileExample starts the id of a social profile.
	profileExample = "sc-creator-profile:"
	sitemapExample = "https://www.example.com/sitemap.xml"
	dateExample    = "2026-01-31"
)

// Limits shared by the tools. Each is sized from Google's quota (200 requests
// per minute and per user, 600 URL inspections per minute and per property) or
// from what fits a client's 60 s request timeout.
const (
	// fanOutConcurrency is how many items of a batch run at once: enough to
	// finish a batch in time, few enough to stay far under Google's quota.
	fanOutConcurrency = 3
	// fanOutBudget stops a batch from starting new items, so the call ends
	// under a 60 s client timeout. Items not started are reported.
	fanOutBudget = 40 * time.Second
	// requestsPerToken is how many upstream requests one rate-limit token of
	// the user's read bucket pays for. The call's own first token is paid by
	// the middleware.
	requestsPerToken = 10
	// valueRunes bounds a third-party value shown to the assistant: a search
	// query, a message, a URL. A URL Google reports fits in it whole.
	valueRunes = 2048
	// listCap bounds the lists inside one result (referring pages, issues).
	listCap = 10
)

// detailedFormat validates response_format: concise (default) or detailed.
func detailedFormat(format string) (bool, error) {
	switch format {
	case "", formatConcise:
		return false, nil
	case formatDetailed:
		return true, nil
	}

	return false, newInputError(`response_format must be "concise" or "detailed"`)
}

// propertyID validates a property id.
func propertyID(s string) (string, error) {
	if !searchconsole.ValidProperty(s) {
		return "", newInputError(fmt.Sprintf("property must look like %q or %q (with the final slash), as list_properties returns it; a social profile starts with %q",
			domainExample, prefixExample, profileExample))
	}

	return s, nil
}

// websiteID validates the id of a property that has URLs and sitemaps, which a
// platform property has not.
func websiteID(s string) (string, error) {
	if _, err := propertyID(s); err != nil {
		return "", err
	}

	if searchconsole.IsPlatform(s) {
		return "", newInputError("this is a platform property (a social profile): it has search performance data only")
	}

	return s, nil
}

// newInputError is a refused argument: an expected outcome for the logs.
func newInputError(msg string) error {
	return &toolError{msg: msg, class: errorClassInvalidArgument}
}

// clean drops control characters (newline and tab kept) and invalid UTF-8:
// text from Search Console is third-party data and must not carry terminal or
// formatting tricks.
func clean(s string) string {
	s = strings.ToValidUTF8(s, "")

	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			return r
		}

		return -1
	}, s)
}

// boundText cleans s and cuts it to at most limit runes; cut reports a cut.
func boundText(s string, limit int) (out string, cut bool) {
	s = clean(s)
	if utf8.RuneCountInString(s) <= limit {
		return s, false
	}

	return string([]rune(s)[:limit]), true
}

// value is a third-party value on one line, bounded.
func value(s string) string {
	s, _ = boundText(s, valueRunes)

	return strings.Join(strings.Fields(s), " ")
}

// values bounds a list of third-party values and each of its items.
func values(in []string) []string {
	in = in[:min(len(in), listCap)]
	out := make([]string, 0, len(in))

	for _, s := range in {
		out = append(out, value(s))
	}

	return out
}

// clampLimit applies a default to an unset limit and checks the bounds.
func clampLimit(limit, def, upper int) (int, error) {
	switch {
	case limit == 0:
		return def, nil
	case limit < 1 || limit > upper:
		return 0, newInputError(fmt.Sprintf("limit must be between 1 and %d", upper))
	}

	return limit, nil
}

// toolset carries the dependencies the tool bodies need beyond the
// Search Console client the middleware hands them.
type toolset struct{ deps Deps }

// Names of the tools that report failed items in the logs.
const (
	toolAddProperties    = "add_properties"
	toolDeleteProperties = "delete_properties"
	toolInspectURLs      = "inspect_urls"
	toolSubmitSitemaps   = "submit_sitemaps"
	toolDeleteSitemaps   = "delete_sitemaps"
)

// itemLog is the logger of tool's failed items.
func (t toolset) itemLog(tool string) itemLog { return itemLog{log: t.deps.logger(), tool: tool} }

// charge pays the bucket tokens (reads, or writes) of a call that fans out to upstream
// requests: one token per requestsPerToken requests, the first token being
// the middleware's. The bucket caps the charge at its burst, so a call never
// becomes impossible; it refuses the call when the user has no tokens left.
func (t toolset) charge(ctx context.Context, write bool, upstream int) error {
	extra := upstream / requestsPerToken
	if extra == 0 {
		return nil
	}

	userID, _ := mcpauth.UserID(ctx)
	if ok, retry := t.deps.Limiter.AllowN(userID, write, extra); !ok {
		kind := rateKindRead
		if write {
			kind = rateKindWrite
		}

		return &toolError{msg: searchconsole.RateLimitedError{RetryAfter: retry}.Error(), rateKind: kind}
	}

	return nil
}

// itemPanic carries a panic of a batch item to the caller's goroutine with
// the stack of the item, where the panic happened.
type itemPanic struct {
	value any
	stack []byte
}

// forEach runs fn for each index in [0, n), at most fanOutConcurrency at once,
// and stops starting items once fanOutBudget has passed or ctx ends. It
// returns the indexes it did not start, and waits for the running items. A
// panic in an item is raised again once all items are done.
func forEach(ctx context.Context, n int, fn func(ctx context.Context, i int)) (notStarted []int) {
	ctx, cancel := context.WithTimeout(ctx, fanOutBudget)
	defer cancel()

	var (
		wg        sync.WaitGroup
		sem       = make(chan struct{}, fanOutConcurrency)
		panicOnce sync.Once
		panicked  *itemPanic
	)

	for i := range n {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			notStarted = append(notStarted, i)

			continue
		}

		wg.Go(func() {
			defer func() { <-sem }()
			// A panic in an item must not crash the server from this goroutine:
			// it is caught here and raised again in the caller's goroutine,
			// where runTool recovers it like any other tool panic.
			defer func() {
				if r := recover(); r != nil {
					panicOnce.Do(func() { panicked = &itemPanic{value: r, stack: debug.Stack()} })
				}
			}()

			fn(ctx, i)
		})
	}

	wg.Wait()

	if panicked != nil {
		panic(*panicked)
	}

	return notStarted
}

// classify splits a failed upstream call into what belongs to one item and
// what ends the whole call. A missing resource, a malformed request and an
// upstream status are the item's own: text is returned. A revoked grant, a
// rate limit, an unreachable Google, a cancellation or an unexpected error
// concern every item and the operator: fatal is returned, to fail the call
// like a single-item tool would.
func classify(err error, notFound string) (text string, fatal error) {
	mapped := mapError(err, notFound)

	te, ok := errors.AsType[*toolError](mapped)
	if !ok {
		return "", mapped
	}

	if te.cause != nil || te.rateKind != "" || te.canceled || te.unreachable || te.class == errorClassUpstreamAuth {
		return "", te
	}

	return te.msg, nil
}

// itemLog logs the failures of a batch tool that the call survives: a failed
// item or a failed part of an answer. Such a failure never reaches the call
// line, which only sees the call's own error. Fixed labels only, never text.
type itemLog struct {
	log  *slog.Logger
	tool string
}

// failed logs one failure of item index. A missing resource only counts in the
// answer, so it is not logged.
func (l itemLog) failed(ctx context.Context, index int, err error) {
	te, ok := errors.AsType[*toolError](err)
	if !ok || te.logClass() == errorClassNotFound {
		return
	}

	attrs := []slog.Attr{
		slog.String("tool", l.tool),
		slog.Int("item", index),
		slog.String(keyErrorClass, te.logClass()),
	}

	if te.cause != nil {
		attrs = append(attrs, slog.Any("error", te.cause))
	}

	l.log.LogAttrs(ctx, te.level(), msgItemFailureLog, attrs...)
}

// invalid logs the refusal of one item's input and returns the text the
// assistant sees.
func (l itemLog) invalid(ctx context.Context, index int, err error) string {
	l.failed(ctx, index, err)

	return err.Error()
}

// classify is the package function of that name, logging the failure of an
// item the call survives.
func (l itemLog) classify(ctx context.Context, index int, err error, notFound string) (text string, fatal error) {
	text, fatal = classify(err, notFound)
	if fatal == nil {
		l.failed(ctx, index, mapError(err, notFound))
	}

	return text, fatal
}

// firstErr keeps the first fatal error of the items of a batch.
type firstErr struct {
	mu  sync.Mutex
	err error
}

func (f *firstErr) set(err error) {
	if err == nil {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.err == nil {
		f.err = err
	}
}

func (f *firstErr) get() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.err
}

// arrayBound is the size range of one array property of an input.
type arrayBound struct {
	field        string
	lower, upper int
}

// inputSchema infers the input schema of In and bounds its arrays.
func inputSchema[In any](bounds ...arrayBound) *jsonschema.Schema {
	var zero In

	s, err := jsonschema.For[In](nil)
	if err != nil {
		// Same outcome as mcp.AddTool on a bad schema: a registration bug.
		panic(fmt.Sprintf("tools: input schema of %T: %v", zero, err))
	}

	for _, b := range bounds {
		prop, ok := s.Properties[b.field]
		if !ok {
			panic(fmt.Sprintf("tools: input schema of %T has no property %q", zero, b.field))
		}

		prop.MinItems, prop.MaxItems = &b.lower, &b.upper
	}

	return s
}

// checkCount repeats an array bound of the schema in the handler, before any
// loop or Google call.
func checkCount(field string, n, upper int, example string) error {
	if n >= 1 && n <= upper {
		return nil
	}

	return newInputError(fmt.Sprintf("%s must hold 1 to %d items, for example [%q]", field, upper, example))
}
