package tools

import "testing"

func TestAChangeCountsOnlyItsOwnLines(t *testing.T) {
	for name, c := range map[string]struct {
		old, new string
		add, rem int
	}{
		"a new file":            {"", "a\nb\n", 2, 0},
		"one line removed":      {"a\nb\nc\nd\n", "a\nb\nd\n", 0, 1},
		"one line replaced":     {"a\nb\nc\n", "a\nx\nc\n", 1, 1},
		"a line without an end": {"", "x", 1, 0},
		"a repeated line":       {"a\n}\n", "a\n}\n}\n", 1, 0},
		"an emptied file":       {"a\nb\n", "", 0, 2},
		"nothing was changed":   {"a\n", "a\n", 0, 0},
	} {
		if add, rem := diffStats(c.old, c.new); add != c.add || rem != c.rem {
			t.Errorf("%s: +%d -%d, want +%d -%d", name, add, rem, c.add, c.rem)
		}
	}
}
