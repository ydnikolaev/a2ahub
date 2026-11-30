package cli

import (
	"strings"
	"testing"
)

// TestSpaceRenameSystemLineDiffRefusesAChangeOutsideTheEntry: the value-level
// read-back proves what the edited manifest MEANS; this proves no other line of
// the file moved — a comment, a sibling entry's formatting, a key order.
func TestSpaceRenameSystemLineDiffRefusesAChangeOutsideTheEntry(t *testing.T) {
	t.Parallel()
	input := strings.Split(""+
		"# the space\n"+
		"space: acme\n"+
		"participants:\n"+
		"  - system: ag-web\n    section: ag-web\n"+
		"  - system: billing\n    section: billing\n    owners: [local:billing]\n"+
		"notification_routes:\n"+
		"  - channel: telegram\n    for: billing\n"+
		"gates: confirm\n", "\n")
	good := strings.Split(""+
		"# the space\n"+
		"space: acme\n"+
		"participants:\n"+
		"  - system: ag-web\n    section: ag-web\n"+
		"  - system: payments\n    section: payments\n    owners: ['local:payments']\n    previous_ids:\n      - billing\n"+
		"notification_routes:\n"+
		"  - channel: telegram\n    for: payments\n"+
		"gates: confirm\n", "\n")
	if err := spaceRenameSystemLineDiff(input, good, "billing", "payments"); err != nil {
		t.Fatalf("the expected rewrite was refused: %v", err)
	}
	for name, mutate := range map[string]func(string) string{
		"a comment line":          func(s string) string { return strings.Replace(s, "# the space", "# the Space", 1) },
		"a sibling entry":         func(s string) string { return strings.Replace(s, "section: ag-web", "section:  ag-web", 1) },
		"a top-level key":         func(s string) string { return strings.Replace(s, "gates: confirm", "gates: autonomous", 1) },
		"a route not for the old": func(s string) string { return strings.Replace(s, "channel: telegram", "channel: slack", 1) },
	} {
		bad := strings.Split(mutate(strings.Join(good, "\n")), "\n")
		if err := spaceRenameSystemLineDiff(input, bad, "billing", "payments"); err == nil {
			t.Errorf("%s changed outside the entry and was accepted", name)
		}
	}
}
