package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A check that passes with the task's work taken away cannot tell whether the
// work is right, whatever changed in the task's files.
func TestACheckThatPassesWithoutTheWorkProvesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		check  string
		write  map[string]string
		proves bool
	}{
		"only that a file is there": {"git hash-object a.txt", map[string]string{"a.txt": "broken\n"}, false},
		"what the scope asks":       {"git grep --no-index -q marhaba a.txt", map[string]string{"a.txt": "marhaba\n"}, true},
		"a new test of new work": {byShell("for t in *_test.py; do [ -e \"$t\" ] || exit 0; sh \"$t\" || exit 1; done",
			"foreach ($t in Get-ChildItem *_test.py) { Invoke-Expression (Get-Content -Raw $t); if ($LASTEXITCODE -ne 0) { exit 1 } }; exit 0"), map[string]string{"a.txt": "marhaba\n", "hi_test.py": "git grep --no-index -q marhaba a.txt\n"}, true},
		"tests only": {byShell("sh hi_test.py", "Invoke-Expression (Get-Content -Raw hi_test.py -ErrorAction Stop); exit $LASTEXITCODE"), map[string]string{"hi_test.py": "git grep --no-index -q hello a.txt\n"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			temp := t.TempDir() // other tests make copies at the same time
			t.Setenv("TMPDIR", temp)
			t.Setenv("TEMP", temp)
			t.Setenv("TMP", temp)
			m, root := workerModel(t, "- [ ] **1** say hello in Arabic\n      needs —\n      touches a.txt, hi_test.py\n      scope: a.txt greets in Arabic\n      check: "+c.check+"\n")
			m.project.StateDir = m.stateDir
			ctx, plan := context.Background(), m.readSpec()
			m.rememberFilesAtStart(ctx, plan, plan.Tasks[0])
			for file, text := range c.write {
				if err := os.WriteFile(filepath.Join(root, file), []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			passed, out, err := m.checkTask(ctx, plan, plan.Tasks[0], "mrcode")
			if err != nil || passed != c.proves {
				t.Fatalf("proved %t: %v\n%s", passed, err, out)
			}
			if !c.proves && !strings.Contains(out, "passes without its work") {
				t.Errorf("the model is not told why: %s", out)
			}
			for file, text := range c.write {
				if got, _ := os.ReadFile(filepath.Join(root, file)); string(got) != text {
					t.Errorf("%s in the project changed to %q", file, got)
				}
			}
			if left, _ := filepath.Glob(filepath.Join(temp, "mrcode-copy-*")); len(left) > 0 {
				t.Errorf("a copy was left behind: %v", left)
			}
		})
	}
}
