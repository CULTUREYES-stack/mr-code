package tools

import "testing"

// A file in a generated folder that git starts to track was not written now.
func TestAFileThatOnlyBecameTrackedIsNotAChange(t *testing.T) {
	before := map[string]string{"main.go": "1"}
	after := map[string]string{"main.go": "1", "vendor/package.tgz": "2"}
	if changed := ChangedFiles(before, after); len(changed) != 0 {
		t.Fatalf("changed = %v", changed)
	}
	if changed := ChangedFiles(after, map[string]string{"main.go": "1", "vendor/package.tgz": "3", "new.go": "4"}); len(changed) != 2 {
		t.Fatalf("a real change was missed: %v", changed)
	}
}
