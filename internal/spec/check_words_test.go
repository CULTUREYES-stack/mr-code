package spec

import "testing"

// A check line reads the same on every machine: check is always a command,
// judge is always the owner's. Deep task ids keep their wires.
func TestCheckLinesReadTheSameEverywhere(t *testing.T) {
	text := "- [ ] **1.2.3** Show the list\n      needs 1.2, 1.2.1\n      judge: Open the app and see the list\n" +
		"- [ ] **2** Build\n      check: `go build ./...` must pass\n" +
		"- [ ] **3** Note\n      check: test -f note.txt\n" +
		"- [ ] **4** Chain\n      check: false; printf finished\n" +
		"- [ ] **5** Words\n      check: Run `go test` and see it pass\n"
	s := Parse(text)
	if len(s.Tasks) != 5 {
		t.Fatalf("tasks = %d", len(s.Tasks))
	}
	first := s.Tasks[0]
	if first.ID != "1.2.3" || len(first.Needs) != 2 || first.Needs[1] != "1.2.1" {
		t.Fatalf("deep ids lost: %+v", first)
	}
	if first.Check != "" || first.Judge != "Open the app and see the list" || !first.Unproved {
		t.Fatalf("a judged task became a command: %+v", first)
	}
	want := []string{"go build ./...", "test -f note.txt", "false; printf finished", "go test"}
	for i, w := range want {
		if got := s.Tasks[i+1].Check; got != w {
			t.Fatalf("task %d check = %q, want %q", i+2, got, w)
		}
	}
}
