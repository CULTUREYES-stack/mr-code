package spec

import "testing"

// TestBlastRadius covers the owner's rule: touching a shared file marks only the
// affected tasks stale, never the whole project. Strictness is why people
// abandon harnesses; the whole is known and only the attention narrows.
func TestBlastRadius(t *testing.T) {
	text := `- [ ] **1** reads cart
      needs —
      touches cart.go
      check: true
- [ ] **2** totals the lines
      needs 1
      touches total.go
      check: true
- [ ] **3** shows the receipt
      needs 2
      touches receipt.go
      check: true
- [ ] **9** unrelated
      needs —
      touches other.go
      check: true
`
	s := Parse(text)

	// The wires alone, as no other task touches the file; the shared file is the
	// next test. Changing task 2's own file affects what it stands on and what stands on it,
	// and nothing else.
	got := s.Affected("2", []string{"total.go"})
	want := map[string]bool{"1": true, "3": true}
	if len(got) != len(want) {
		t.Fatalf("affected by total.go = %v, want 1 and 3 only", got)
	}
	for _, id := range got {
		if !want[id] {
			t.Fatalf("affected by total.go = %v, task %s is unrelated", got, id)
		}
	}

	// A change to a file no task touches affects only the wires, never a stranger.
	got = s.Affected("2", []string{"nothing.go"})
	for _, id := range got {
		if id == "9" {
			t.Fatal("an unrelated task was marked stale: that is strict, not scoped")
		}
	}
}

// TestBlastRadiusUsesTouches covers a shared file: two tasks that both touch it
// are both affected, even without a wire between them.
func TestBlastRadiusUsesTouches(t *testing.T) {
	text := `- [ ] **1** one
      needs —
      touches shared.go
      check: true
- [ ] **2** two
      needs —
      touches shared.go
      check: true
- [ ] **3** three
      needs —
      touches own.go
      check: true
`
	s := Parse(text)
	got := s.Affected("2", []string{"shared.go"})
	found := false
	for _, id := range got {
		if id == "1" {
			found = true
		}
		if id == "3" {
			t.Fatal("task 3 does not touch shared.go and has no wire to 2")
		}
	}
	if !found {
		t.Fatalf("affected = %v, want task 1 because it also touches shared.go", got)
	}
}

// TestBlastRadiusDirectory covers a touched area written as a directory: a change
// anywhere under it belongs to that area.
func TestBlastRadiusDirectory(t *testing.T) {
	text := `- [ ] **1** one
      needs —
      touches internal/spec/
      check: true
- [ ] **2** two
      needs —
      touches cmd/
      check: true
`
	s := Parse(text)
	got := s.Affected("2", []string{"internal/spec/spec.go"})
	if len(got) != 1 || got[0] != "1" {
		t.Fatalf("affected = %v, want task 1 for a file under internal/spec/", got)
	}
}
