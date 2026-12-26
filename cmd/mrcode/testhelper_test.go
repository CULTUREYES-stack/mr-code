package main

import (
	"context"
	"path/filepath"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// newTestProject builds a project rooted at dir with commands allowed, so the
// evaluator can fingerprint the workspace exactly as the app does.
func newTestProject(dir string) (*tools.Project, error) {
	project, err := tools.NewProject(dir, nil)
	if err != nil {
		return nil, err
	}
	// This owner says yes to every step and keeps tasks to the plan.
	project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) { return action != scopeAction, nil }
	project.StateDir = filepath.Join(dir, ".state")
	return project, nil
}
