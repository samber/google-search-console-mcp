package tools

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/samber/google-search-console-mcp/internal/searchconsole"
)

// toolByName returns a registered tool as the client sees it.
func toolByName(t *testing.T, h *harness, name string) (description, schema string) {
	t.Helper()

	for tool, err := range h.session.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatalf("list tools: %v", err)
		}

		if tool.Name != name {
			continue
		}

		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("marshal schema: %v", err)
		}

		return tool.Description, string(raw)
	}

	t.Fatalf("tool %s is not registered", name)

	return "", ""
}

// TestTexts_SayWhatAlreadyWorks: social profiles and several values per filter
// work already, and the assistant only learns it from these texts.
func TestTexts_SayWhatAlreadyWorks(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	for _, tool := range []string{toolQueryAnalytics, toolCompareAnalytics} {
		_, schema := toolByName(t, h, tool)

		const want = "branded is branded or non_branded; for several countries or devices use operator regex, such as fra|usa"
		if !strings.Contains(schema, want) {
			t.Errorf("%s: schema lacks %q", tool, want)
		}
	}

	description, _ := toolByName(t, h, toolListProperties)
	if !strings.HasPrefix(description, "List the websites and social profiles (properties) of the user's Google Search Console account") {
		t.Errorf("list_properties description = %q", description)
	}

	const profile = "An sc-creator-profile: id is a social profile (YouTube, Instagram, TikTok, X), with performance data only. "
	if !strings.Contains(serverInstructions, "URLs under that prefix. "+profile) {
		t.Errorf("instructions lack the social profile sentence after the prefix sentence")
	}

	_, err := propertyID("example.com")
	if want := `property must look like "sc-domain:example.com" or "https://www.example.com/" (with the final slash), ` +
		`as list_properties returns it; a social profile starts with "sc-creator-profile:"`; err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
}

// TestQueryAnalytics_SeveralCountriesWithOneRegex: a regular expression is how
// several values of a dimension are asked; Google receives it unchanged.
func TestQueryAnalytics_SeveralCountriesWithOneRegex(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.ok(toolQueryAnalytics, map[string]any{
		argProperty: testDomain,
		argFilters:  []map[string]any{{argDimension: dimCountry, argOperator: opRegex, argValue: "fra|usa"}},
	}, nil)

	want := []searchconsole.Filter{{Dimension: "country", Operator: "includingRegex", Expression: "fra|usa"}}
	if got := h.client.sentQueries(); len(got) != 1 || !reflect.DeepEqual(got[0].Filters, want) {
		t.Errorf("filters = %+v, want %+v", got, want)
	}
}
