package main

import (
	"fmt"
	"slices"
	"testing"
)

func TestAWholeNewOrRemovedFolderIsOneLine(t *testing.T) {
	before := map[string]string{"go.mod": "a", "internal/x.go": "b"}
	after := map[string]string{"go.mod": "a", "internal/x.go": "b", "internal/y.go": "c", "lonely/one.go": "d"}
	var changed []string
	for i := 0; i < 500; i++ {
		name := fmt.Sprintf(".scratch/home/go/pkg/mod/m%d/f.go", i)
		after[name] = "x"
		changed = append(changed, name)
	}
	changed = append(changed, "internal/y.go", "lonely/one.go")
	got := wholeFolders(changed, before, after)
	want := []string{".scratch", "internal/y.go", "lonely/one.go"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	// The same folder taken away again is one line too.
	if got := wholeFolders(changed[:500], after, before); !slices.Equal(got, []string{".scratch"}) {
		t.Fatalf("a removed folder: got %v", got)
	}
}
