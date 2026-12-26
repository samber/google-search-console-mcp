package tools

import (
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

// Log level names as the JSON handler writes them.
const (
	levelNameInfo  = "INFO"
	levelNameWarn  = "WARN"
	levelNameError = "ERROR"
)

// opQuery is the operation the status error names.
const opQuery = "query analytics"

// Every failed call says why in its log line: before, only an internal error or
// an unreachable Google was classified, so a Google 5xx logged one info line.
func TestFailureLogs_EveryFailureHasAClass(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		err   error
		want  string
		class string
		level string
	}{
		{"google status", searchconsole.UpstreamStatusError{Op: opQuery, Status: 503}, searchconsole.UpstreamStatusError{Op: opQuery, Status: 503}.Error(), errorClassUpstreamStatus, levelNameWarn},
		{"not found", searchconsole.ErrNotFound, msgNotFound, errorClassNotFound, levelNameInfo},
		{"invalid argument", fmt.Errorf("search console: %w", searchconsole.ErrInvalidArgument), msgInvalidArgument, errorClassInvalidArgument, levelNameInfo},
		{"upstream auth", searchconsole.ErrUpstreamAuth, msgUpstreamAuth, errorClassUpstreamAuth, levelNameInfo},
		{"no access", searchconsole.ErrNoAccess, msgNoAccess, errorClassNoAccess, levelNameInfo},
		{"internal", errors.New("boom"), msgInternal, errorClassInternal, levelNameError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h, buf := logHarness(t, slog.LevelInfo)
			h.client.setErr(methodQuery, tc.err)
			h.fail(toolQueryAnalytics, queryArgs(), tc.want)

			rec := toolLine(t, buf, toolQueryAnalytics)
			if rec[keyErrorClass] != tc.class || rec["level"] != tc.level || rec[keyStatus] != statusError {
				t.Errorf("line = %v, want class %q at %s", rec, tc.class, tc.level)
			}
		})
	}
}

// A failed batch item is logged with its index and class, whatever the cause;
// only a missing resource is left out, as a normal outcome counted in metrics.
func TestFailureLogs_BatchItemsAreLogged(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	urls := []string{testPrefix + "a", testPrefix + "b"}
	h.client.setItemErr(urls[0], searchconsole.UpstreamStatusError{Op: "inspect url", Status: 500})
	h.client.setItemErr(urls[1], searchconsole.ErrNotFound)

	var out InspectOutput

	h.ok(toolInspectURLs, map[string]any{argProperty: testDomain, argURLs: urls}, &out)

	lines := buf.lines(t, msgItemFailureLog)
	if len(lines) != 1 {
		t.Fatalf("item failure lines = %v, want 1 (the not found item is not logged)", lines)
	}

	if lines[0]["item"] != float64(0) || lines[0][keyErrorClass] != errorClassUpstreamStatus || lines[0]["level"] != levelNameWarn {
		t.Errorf("item failure line = %v", lines[0])
	}
}
