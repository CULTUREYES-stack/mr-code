package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// roadOrder is the driver's path, in words the owner reads. The step is the
// furthest point reached, not a gate: the spec decides what must be proven.
var roadOrder = [...]string{"understand", "investigate", "agree", "build", "verify", "close"}

// job is the loaded spec plus what the owner has decided about it. It holds no
// evidence: that lives in one place, the evaluator.
type job struct {
	spec.Spec
	blueprint string
	objective string
	step      string
	board     taskBoard
	decisions string
}

// loadJob reads the locked blueprint and the owner's decisions for it. It returns
// nil when no blueprint is locked, which is not an error.
func (m *model) loadJob() (*job, error) {
	data, err := os.ReadFile(filepath.Join(m.stateDir, "blueprint.md"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	snapshot := string(data)
	parsed := spec.Parse(snapshot)
	if parsed.ID == "" {
		return nil, nil
	}
	j := &job{Spec: parsed, blueprint: snapshot, step: "agree"}
	dir := filepath.Join(m.stateDir, "jobs", j.ID)
	if body, err := os.ReadFile(filepath.Join(dir, "objective")); err == nil {
		j.objective = string(body)
	}
	if body, err := os.ReadFile(filepath.Join(dir, "decisions")); err == nil {
		j.decisions = string(body)
	}
	if body, err := os.ReadFile(filepath.Join(dir, "step")); err == nil {
		step := strings.TrimSpace(string(body))
		for _, known := range roadOrder {
			if known == step {
				j.step = step
				break
			}
		}
	}
	return j, nil
}

// saveJobStep records how far the job has reached.
func (m *model) saveJobStep(j *job) error {
	if j == nil {
		return nil
	}
	return writeState(filepath.Join(m.stateDir, "jobs", j.ID, "step"), []byte(j.step), false)
}

// roadLabel names the current step for the screen.
func (j *job) roadLabel() string {
	if j == nil {
		return ""
	}
	return j.step
}
