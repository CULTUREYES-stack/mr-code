package spec

import "testing"

// TestOrderIsEnforced covers the agenda: a task cannot start before the tasks it
// stands on are proven. Next reports the one task that may begin now.
func TestOrderIsEnforced(t *testing.T) {
	text := `- [ ] **1** root
      needs —
      check: true
- [ ] **2** second
      needs 1
      check: true
- [ ] **3** third
      needs 2
      check: true
- [ ] **9** beside
      needs 1
      check: true
`
	s := Parse(text)
	proven := map[string]bool{}

	// Nothing is proven, so only the root may start.
	next, ok := s.Next(proven)
	if !ok || next != "1" {
		t.Fatalf("next = %q, %v; only the root may start", next, ok)
	}

	// Task 2 needs 1; proving 1 opens both 2 and 9.
	proven["1"] = true
	next, ok = s.Next(proven)
	if !ok || next != "2" {
		t.Fatalf("next = %q, %v; want 2 once 1 is proven", next, ok)
	}

	// Task 3 is still blocked until 2 is proven.
	proven["2"] = true
	next, ok = s.Next(proven)
	if !ok || next != "3" {
		t.Fatalf("next = %q, %v; want 3 once 2 is proven", next, ok)
	}

	// Everything proven: nothing left to start.
	proven["3"], proven["9"] = true, true
	if next, ok := s.Next(proven); ok {
		t.Fatalf("next = %q after everything is proven", next)
	}
}

// TestRefusedExplainsItself covers the running task being refused: the reason
// names the task it is waiting for, so the owner is never told "no" without why.
func TestRefusedExplainsItself(t *testing.T) {
	text := `- [ ] **1** root
      needs —
      check: true
- [ ] **2** second
      needs 1
      check: true
`
	s := Parse(text)
	reason := s.Refuse("2", map[string]bool{})
	if reason == "" {
		t.Fatal("2 was allowed to start before 1 was proven")
	}
	if !contains(reason, "1") {
		t.Fatalf("reason does not name what it waits for: %q", reason)
	}
	if s.Refuse("2", map[string]bool{"1": true}) != "" {
		t.Fatal("2 was refused after 1 was proven")
	}
}

func contains(s, part string) bool {
	for i := 0; i+len(part) <= len(s); i++ {
		if s[i:i+len(part)] == part {
			return true
		}
	}
	return false
}
