package tools

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// positionChangeNote is the sign convention, word for word.
const positionChangeNote = "position_change is recent minus earlier: negative is better."

func TestCompareAnalytics_SaysTheSignOfPositionChange(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		args map[string]any
		want bool
	}{
		"rows":        {map[string]any{argDimensions: []string{dimQuery}}, true},
		"totals only": {map[string]any{}, false},
		"no row left": {map[string]any{argDimensions: []string{dimQuery}, argMinImpressions: 1000}, false},
		"no position": {map[string]any{argDimensions: []string{dimPage}, argSearchType: typeDiscover}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.client.analytics = answer(row(5, 50, 3, "alpha"))
			tc.args[argProperty] = testDomain

			var out CompareOutput

			h.ok(toolCompareAnalytics, tc.args, &out)

			if got := slices.Contains(out.Notes, positionChangeNote); got != tc.want {
				t.Errorf("notes = %q, want the sign note: %v", out.Notes, tc.want)
			}
		})
	}
}

func TestCompareAnalytics_DescriptionSaysTheSignOfPositionChange(t *testing.T) {
	t.Parallel()

	res, err := newHarness(t).session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, tool := range res.Tools {
		if tool.Name == toolCompareAnalytics && !strings.Contains(tool.Description, positionChangeNote) {
			t.Errorf("description = %q", tool.Description)
		}
	}
}
