package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// Where every step is trusted, weaker tests go back to the model first and to
// the owner when they come back the same; a run nobody watches never takes
// them as accepted.
func TestTrustedNeverAcceptsWeakerTests(t *testing.T) {
	for _, headless := range []bool{false, true} {
		m, root := workerModel(t, "- [ ] **1** Fix add\n  touches calc_test.go\n  scope: x\n  check: git hash-object calc_test.go")
		file := filepath.Join(root, "calc_test.go")
		if err := os.WriteFile(file, []byte(goTests), 0o644); err != nil {
			t.Fatal(err)
		}
		m.permissionMode, m.headless = "trusted", headless
		asked, accept := 0, false
		m.project.ApproveCommand = m.approver(func(_ context.Context, action, _ string) (bool, error) {
			if action == testWatchAction {
				asked++
			}
			return accept, nil
		}, func(string, string) {})
		ctx, plan := context.Background(), m.readSpec()
		m.rememberTestsAtStart(ctx, plan.ID, "1")
		if err := os.WriteFile(file, []byte("package calc\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		check := func() (bool, string) {
			passed, out, err := m.checkTask(ctx, plan, plan.Tasks[0], "mrcode")
			if err != nil {
				t.Fatal(err)
			}
			return passed, out
		}
		if passed, out := check(); passed || asked != 0 || !strings.Contains(out, "Put back what was lost") {
			t.Fatalf("headless %t, first: passed %t, asked %d, %s", headless, passed, asked, out)
		}
		accept = true
		// Standing by them sends the question to the owner, with no file changed.
		var work agent.Agent
		m.drivePlan(&work, plan)
		if _, _, err := work.Progress(ctx, nil); err != nil {
			t.Fatal(err)
		}
		said, _, err := work.Ready(ctx)
		board, _ := m.evaluateSpec(ctx, plan)
		if passed := board.Proven+board.Built > 0; err != nil || passed == headless || asked != map[bool]int{false: 1, true: 0}[headless] {
			t.Fatalf("headless %t, again: passed %t, asked %d, %v\n%s", headless, passed, asked, err, said)
		}
	}
}
