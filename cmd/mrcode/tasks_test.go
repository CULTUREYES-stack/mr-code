package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

func TestLockedJobProofStaysConsistentAcrossSessions(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	for _, args := range [][]string{{"init"}, {"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "Initial"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = m.root
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	project, err := tools.NewProject(m.root, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.project = project
	ctx := context.Background()
	snapshot := "- [x] Checkout works :: npm run test:e2e\n- [ ] The app builds :: npm run build\n```text\n- [ ] Example :: unrelated\n```"
	planID, obligations := parseObligations(snapshot)
	workspace := project.Workspace(ctx)
	if len(obligations) != 2 || workspace == "" {
		t.Fatal("invalid plan or workspace")
	}
	if err := os.WriteFile(filepath.Join(m.stateDir, "blueprint.md"), []byte(snapshot), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.stateDir, "jobs", planID), 0700); err != nil {
		t.Fatal(err)
	}
	j := &job{id: planID, step: roadBuild, obligations: obligations}
	zero, one := 0, 1
	check := provider.Execution{Plan: planID, Command: "npm run test:e2e", Status: "passed", Workspace: workspace, ExitCode: &zero}
	build := provider.Execution{Plan: planID, Command: "npm run build", Status: "passed", Workspace: workspace, ExitCode: &zero}
	projectWorkspace := func(context.Context) string { return project.Workspace(ctx) }
	for _, view := range []struct {
		record *provider.Execution
		want   string
	}{
		{nil, "0/2 locked checks passed · Open"},
		{&check, "1/2 locked checks passed · Open"},
		{&build, "2/2 locked checks passed · Verified"},
		{&provider.Execution{Plan: planID, Command: build.Command, Status: "failed", ExitCode: &one}, "1/2 locked checks passed · Open"},
		{&build, "2/2 locked checks passed · Verified"},
	} {
		if view.record != nil {
			if err := m.recordExecution(*view.record); err != nil {
				t.Fatal(err)
			}
		}
		claim := []provider.Message{{Role: "assistant", Content: "Done. Everything passed."}}
		got, err := j.evaluate(ctx, m.stateDir, projectWorkspace, claim)
		other, otherErr := (&job{id: planID, step: roadBuild, obligations: obligations}).evaluate(ctx, m.stateDir, projectWorkspace, nil)
		if err != nil || otherErr != nil || !strings.EqualFold(got.summary, other.summary) || !strings.Contains(got.summary, view.want) {
			t.Fatalf("summary=%q other=%q err=%v otherErr=%v", got.summary, other.summary, err, otherErr)
		}
	}
	if err := os.WriteFile(filepath.Join(m.root, "human-edit"), []byte("changed after verification"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := j.evaluate(ctx, m.stateDir, projectWorkspace, nil)
	if err != nil || !got.pending || !strings.Contains(got.details, "stale after workspace change") {
		t.Fatalf("pending=%v details=%s: err=%v", got.pending, got.details, err)
	}
	fmt.Println("All consistent across sessions.")
}
