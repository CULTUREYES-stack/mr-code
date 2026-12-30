package main

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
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

func TestALongFileListCannotHangTheRecheck(t *testing.T) {
	var touches []string
	for i := 0; i < 7000; i++ {
		touches = append(touches, fmt.Sprintf(".scratch/m%d/f.go", i))
	}
	plan := spec.Spec{Tasks: []spec.Task{{ID: "1", Touches: touches}, {ID: "2", Needs: []string{"1"}, Touches: append([]string{"b.go"}, touches[:7000]...)}, {ID: "3", Touches: []string{"c.go"}}}}
	start := time.Now()
	got := recheckSet(plan, plan.Tasks[0])
	if time.Since(start) > 10*time.Second {
		t.Fatalf("the recheck took %s", time.Since(start))
	}
	if !slices.Contains(got, "2") || slices.Contains(got, "3") {
		t.Fatalf("got %v", got)
	}
}
