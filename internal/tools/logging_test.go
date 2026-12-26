package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/samber/google-search-console-mcp/internal/limits"
	"github.com/samber/google-search-console-mcp/internal/obs"
	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

const (
	// secretQuery is account data that must never reach an info log.
	secretQuery = "secret search query"
	// fakeGoogleStatus is the status the fake client reports.
	fakeGoogleStatus = 203
)

// syncBuffer is a goroutine-safe log sink: the MCP handler logs from server
// goroutines while the test reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// lines decodes every JSON log record whose msg is msg.
func (b *syncBuffer) lines(t *testing.T, msg string) []map[string]any {
	t.Helper()

	var out []map[string]any

	for raw := range strings.SplitSeq(strings.TrimSpace(b.String()), "\n") {
		if raw == "" {
			continue
		}

		var rec map[string]any
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			t.Fatalf("log line %q is not JSON: %v", raw, err)
		}

		if rec["msg"] == msg {
			out = append(out, rec)
		}
	}

	return out
}

// statusClient reports a Google status on every analytics query, as the real
// client's hook does in production.
type statusClient struct {
	*fakeClient
}

func (s statusClient) QueryAnalytics(ctx context.Context, property string, q searchconsole.AnalyticsQuery) (searchconsole.AnalyticsResult, error) {
	obs.RecordGoogleStatus(ctx, fakeGoogleStatus)
	return s.fakeClient.QueryAnalytics(ctx, property, q)
}

type statusFactory struct{ client statusClient }

func (f statusFactory) SearchConsole(context.Context, string) (searchconsole.Client, error) {
	return f.client, nil
}

// logHarness builds a harness logging JSON at level into the returned buffer.
func logHarness(t *testing.T, level slog.Level, opts ...harnessOption) (*harness, *syncBuffer) {
	t.Helper()

	buf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: level}))

	opts = append([]harnessOption{func(d *Deps) {
		d.Logger = logger

		base, ok := d.SearchConsole.(*fakeFactory)
		if !ok {
			t.Fatalf("default factory is %T, want *fakeFactory", d.SearchConsole)
		}

		d.SearchConsole = statusFactory{client: statusClient{fakeClient: base.client}}
	}}, opts...)

	return newHarness(t, opts...), buf
}

// secretRow answers a query with secretQuery as its only row.
func secretRow(searchconsole.AnalyticsQuery) searchconsole.AnalyticsResult {
	return searchconsole.AnalyticsResult{Rows: []searchconsole.AnalyticsRow{{Keys: []string{secretQuery}, Clicks: 1, Impressions: 2}}}
}

// secretArgs is a call whose argument holds secretQuery.
func secretArgs() map[string]any {
	return map[string]any{argProperty: testDomain, argFilters: []map[string]any{{argDimension: dimQuery, argValue: secretQuery}}}
}

func toolLine(t *testing.T, buf *syncBuffer, tool string) map[string]any {
	t.Helper()

	for _, rec := range buf.lines(t, "tool call") {
		if rec["tool"] == tool {
			return rec
		}
	}

	t.Fatalf("no tool call line for %s in:\n%s", tool, buf.String())

	return nil
}

func TestToolLog_InfoHasNoPayload(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	h.client.analytics = secretRow
	h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}, nil)

	rec := toolLine(t, buf, toolQueryAnalytics)
	if rec["level"] != "INFO" {
		t.Errorf("level = %v, want INFO", rec["level"])
	}

	for _, key := range []string{"args", "result"} {
		if _, ok := rec[key]; ok {
			t.Errorf("info line has %q", key)
		}
	}

	want := map[string]any{
		"user_id":       testUserID,
		keyStatus:       "ok",
		"google_status": float64(fakeGoogleStatus),
		"result_count":  float64(1),
	}
	for k, v := range want {
		if rec[k] != v {
			t.Errorf("%s = %v, want %v", k, rec[k], v)
		}
	}

	if _, ok := rec["duration_ms"].(float64); !ok {
		t.Errorf("duration_ms = %v, want a number", rec["duration_ms"])
	}

	if strings.Contains(buf.String(), secretQuery) {
		t.Errorf("info logs contain a search query:\n%s", buf.String())
	}
}

func TestToolLog_DebugHasPayload(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelDebug)
	h.client.analytics = secretRow
	h.ok(toolQueryAnalytics, map[string]any{argProperty: testDomain, argDimensions: []string{dimQuery}}, nil)

	rec := toolLine(t, buf, toolQueryAnalytics)

	args, ok := rec["args"].(map[string]any)
	if !ok || !reflect.DeepEqual(args[argDimensions], []any{dimQuery}) {
		t.Errorf("args = %v, want the dimensions", rec["args"])
	}

	result, err := json.Marshal(rec["result"])
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}

	if !strings.Contains(string(result), secretQuery) {
		t.Errorf("result = %s, want the search query", result)
	}
}

func TestToolLog_ResultCounts(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	h.ok(toolListProperties, map[string]any{}, nil)
	h.ok(toolDeleteProperties, map[string]any{argProperties: []string{testDomain}}, nil)

	for tool, want := range map[string]float64{toolListProperties: 3, toolDeleteProperties: 1} {
		rec := toolLine(t, buf, tool)
		if rec["result_count"] != want {
			t.Errorf("%s result_count = %v, want %v", tool, rec["result_count"], want)
		}
		// Neither tool reached the status hook of the fake.
		if rec["google_status"] != float64(0) {
			t.Errorf("%s google_status = %v, want 0", tool, rec["google_status"])
		}
	}
}

// metricValue returns the counter value of the first series of the named
// family whose labels match, or 0 when none does.
func metricValue(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) float64 {
	t.Helper()

	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	for _, f := range families {
		if f.GetName() != name {
			continue
		}

	next:
		for _, metric := range f.GetMetric() {
			for _, l := range metric.GetLabel() {
				if labels[l.GetName()] != l.GetValue() {
					continue next
				}
			}

			return metric.GetCounter().GetValue()
		}
	}

	return 0
}

func TestToolLog_RateLimitedAndMetrics(t *testing.T) {
	t.Parallel()

	reg := prometheus.NewRegistry()
	m := obs.NewMetrics(reg)
	h, buf := logHarness(t, slog.LevelInfo, func(d *Deps) {
		d.Limiter = limits.New(1000, 1)
		d.Metrics = m
	})
	h.ok(toolAddProperties, map[string]any{argProperties: []string{testDomain}}, nil)

	res := h.call(toolAddProperties, map[string]any{argProperties: []string{testDomain}})
	if !res.IsError {
		t.Fatal("second write was not rate limited")
	}

	h.client.setErr(methodQuery, searchconsole.RateLimitedError{RetryAfter: time.Second})
	h.call(toolQueryAnalytics, queryArgs())

	if rec := toolLine(t, buf, toolQueryAnalytics); rec[keyStatus] != "rate_limited" {
		t.Errorf("query status = %v, want rate_limited", rec[keyStatus])
	}

	statuses := map[string]int{}

	for _, rec := range buf.lines(t, "tool call") {
		if rec["tool"] == toolAddProperties {
			status, ok := rec[keyStatus].(string)
			if !ok {
				t.Fatalf("status = %v, want a string", rec[keyStatus])
			}

			statuses[status]++
		}
	}

	if statuses["ok"] != 1 || statuses["rate_limited"] != 1 {
		t.Errorf("add_properties statuses = %v, want one ok and one rate_limited", statuses)
	}

	checks := []struct {
		name   string
		labels map[string]string
		want   float64
	}{
		{"google_search_console_mcp_tool_calls_total", map[string]string{"tool": toolAddProperties, keyStatus: "ok"}, 1},
		{"google_search_console_mcp_tool_calls_total", map[string]string{"tool": toolAddProperties, keyStatus: "rate_limited"}, 1},
		{"google_search_console_mcp_tool_calls_total", map[string]string{"tool": toolQueryAnalytics, keyStatus: "rate_limited"}, 1},
		{"google_search_console_mcp_rate_limited_total", map[string]string{"kind": "write"}, 1},
		{"google_search_console_mcp_rate_limited_total", map[string]string{"kind": "google"}, 1},
	}
	for _, c := range checks {
		if got := metricValue(t, reg, c.name, c.labels); got != c.want {
			t.Errorf("%s%v = %v, want %v", c.name, c.labels, got, c.want)
		}
	}

	if n := testutil.CollectAndCount(reg, "google_search_console_mcp_tool_call_duration_seconds"); n == 0 {
		t.Error("no tool latency histogram")
	}
}

func TestMapError_InternalErrorHidesCause(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	cause := errors.New("search console query: dial tcp 10.0.0.1:443: connection refused")
	h.client.setErr(methodQuery, cause)
	h.fail(toolQueryAnalytics, secretArgs(), msgInternal)

	if rec := toolLine(t, buf, toolQueryAnalytics); rec[keyStatus] != "error" {
		t.Errorf("status = %v, want error", rec[keyStatus])
	}

	failed := buf.lines(t, "tool call failed")
	if len(failed) != 1 {
		t.Fatalf("tool call failed lines = %d, want 1:\n%s", len(failed), buf.String())
	}

	if failed[0]["level"] != "ERROR" || failed[0]["error"] != cause.Error() || failed[0]["tool"] != toolQueryAnalytics {
		t.Errorf("failure line = %v, want ERROR with the cause", failed[0])
	}

	if strings.Contains(buf.String(), secretQuery) {
		t.Errorf("logs contain the tool argument:\n%s", buf.String())
	}
}

func TestMapError_KnownErrorsPassThrough(t *testing.T) {
	t.Parallel()

	cases := []struct {
		err  error
		want string
	}{
		{searchconsole.UpstreamStatusError{Op: "query analytics", Status: 503}, "search console query analytics: google returned HTTP 503"},
		{searchconsole.ErrNoAccess, msgNoAccess},
		{searchconsole.ErrQuotaExceeded, msgQuota},
		{searchconsole.RateLimitedError{RetryAfter: time.Second}, "rate limited, retry after 1s"},
		{errors.New("boom"), msgInternal},
	}
	for _, c := range cases {
		got := mapError(c.err, msgNotFound)
		if got.Error() != c.want {
			t.Errorf("mapError(%v) = %q, want %q", c.err, got.Error(), c.want)
		}
	}
}

func TestToolLog_GoogleUnreachable(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	cause := searchconsole.UnreachableError{Op: "query analytics", Err: errors.New("dial tcp 142.250.0.1:443: connect: connection refused")}
	h.client.setErr(methodQuery, cause)
	h.fail(toolQueryAnalytics, secretArgs(), msgUnreachable)

	if rec := toolLine(t, buf, toolQueryAnalytics); rec[keyStatus] != "error" {
		t.Errorf("status = %v, want error", rec[keyStatus])
	}

	failed := buf.lines(t, "tool call failed")
	if len(failed) != 1 || failed[0]["level"] != "WARN" || failed[0]["error"] != cause.Error() {
		t.Fatalf("tool call failed lines = %v, want one WARN line with the cause", failed)
	}

	if strings.Contains(buf.String(), secretQuery) || strings.Contains(buf.String(), "https://") {
		t.Errorf("logs contain the query or a URL:\n%s", buf.String())
	}
}

func TestToolCallCanceledIsInfo(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	h.client.setErr(methodQuery, fmt.Errorf("search console query: %w", context.Canceled))
	h.fail(toolQueryAnalytics, queryArgs(), msgCanceled)

	rec := toolLine(t, buf, toolQueryAnalytics)
	if rec[keyStatus] != statusCanceled || rec["level"] != "INFO" {
		t.Errorf("line = %v, want INFO with status canceled", rec)
	}

	// Classed, so that a failed call always says why, but at info: the client left.
	if rec[keyErrorClass] != errorClassCanceled {
		t.Errorf("canceled call class = %v, want %q", rec[keyErrorClass], errorClassCanceled)
	}

	if got := mapError(context.Canceled, msgNotFound).Error(); got != msgCanceled {
		t.Errorf("context.Canceled = %q", got)
	}

	if failed := buf.lines(t, "tool call failed"); len(failed) != 0 {
		t.Errorf("canceled call logged as a failure: %v", failed)
	}

	if strings.Contains(buf.String(), `"level":"ERROR"`) {
		t.Errorf("canceled call logged at error:\n%s", buf.String())
	}
}
