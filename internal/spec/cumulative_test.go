package spec

import "testing"

// TestCumulativeProof covers the rule that a task is not done alone: closing
// task n requires every task that stands under it to pass as well, against the
// code as it is now. A pass with a broken earlier task stays open.
func TestCumulativeProof(t *testing.T) {
	text := `- [ ] **1** root
      needs —
      check: true
- [ ] **2** second
      needs 1
      check: true
- [ ] **3** third
      needs 2
      check: true
`
	s := Parse(text)

	// Everything passed once, so the chain looked fine.
	result := map[string]bool{"1": true, "2": true, "3": true}
	if open := s.OpenAt("3", result); len(open) != 0 {
		t.Fatalf("3 should close: %v", open)
	}

	// Task 1 breaks later. Task 3 cannot close even though its own check passed.
	result["1"] = false
	open := s.OpenAt("3", result)
	if len(open) == 0 {
		t.Fatal("3 closed while task 1 was failing: cumulative proof is not enforced")
	}
	if open[0] != "1" {
		t.Fatalf("open = %v, want task 1 named first", open)
	}
}

// TestCumulativeNamesEveryGap covers a chain with two breaks: the report must
// name all of them, not just the first, so the owner sees the whole picture.
func TestCumulativeNamesEveryGap(t *testing.T) {
	text := `- [ ] **1** root
      needs —
      check: true
- [ ] **2** second
      needs 1
      check: true
- [ ] **3** third
      needs 2
      check: true
`
	s := Parse(text)
	open := s.OpenAt("3", map[string]bool{})
	if len(open) != 3 || open[0] != "1" || open[1] != "2" || open[2] != "3" {
		t.Fatalf("open = %v, want 1, 2 and 3 named oldest first", open)
	}
}

// TestRootClosesAlone covers the first task: nothing stands under it, so it
// closes on its own check.
func TestRootClosesAlone(t *testing.T) {
	s := Parse("- [ ] **1** root\n      needs —\n      check: true\n")
	if open := s.OpenAt("1", map[string]bool{}); len(open) != 1 || open[0] != "1" {
		t.Fatalf("open = %v, want the root itself", open)
	}
	if open := s.OpenAt("1", map[string]bool{"1": true}); len(open) != 0 {
		t.Fatalf("root did not close on its own pass: %v", open)
	}
}
