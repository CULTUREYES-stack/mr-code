package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// A plan has its own identity, kept beside its text: an id fixed when the
// owner approves it, its name, and the project it belongs to. The text can
// grow later (an approved addition) without losing the proof recorded against
// the plan, and a plan can never be taken for another project's plan.
//
// One project has at most one open plan. Approving a new one files the open
// plan with its proof; finishing or unlocking a plan files it the same way.
// rewritePlan and openForTask also write the locked plan.

type planRecord struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Project  string `json:"project"`
	Approved string `json:"approved"`
	// Size is how big the change was judged, and SizeFacts why.
	Size      string `json:"size,omitempty"`
	SizeFacts string `json:"size_facts,omitempty"`
	// Change is the judgement itself, and Allotted how it is worked on.
	Change   *changeSize `json:"change,omitempty"`
	Allotted []string    `json:"allotted,omitempty"`
	// Closed and Reason are set when the plan is filed.
	Closed string `json:"closed,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func (m *model) blueprintPath() string { return filepath.Join(m.stateDir, "blueprint.md") }
func (m *model) planPath() string      { return filepath.Join(m.stateDir, "plan.json") }

// openPlan reads the project's open plan: its text, parsed with the plan's own
// id, and its record. ok is false when the project has no open plan.
func (m *model) openPlan() (text string, plan spec.Spec, record planRecord, ok bool) {
	if m.launch || m.stateDir == "" {
		return "", spec.Spec{}, planRecord{}, false
	}
	data, err := os.ReadFile(m.blueprintPath())
	if err != nil {
		return "", spec.Spec{}, planRecord{}, false
	}
	text = string(data)
	plan = spec.Parse(text)
	if plan.ID == "" {
		return "", spec.Spec{}, planRecord{}, false
	}
	if raw, err := os.ReadFile(m.planPath()); err == nil && json.Unmarshal(raw, &record) == nil && record.ID != "" {
		if record.Project != "" && filepath.Clean(record.Project) != filepath.Clean(m.root) {
			// Another project's plan: never shown or worked on here.
			return "", spec.Spec{}, planRecord{}, false
		}
		plan.ID = record.ID
	} else {
		record = planRecord{ID: plan.ID, Name: planName(text, plan), Project: m.root}
	}
	return text, plan, record, true
}

// lockPlan makes the reviewed text the project's open plan. An open plan with
// different text is filed first, with its proof, so approving never fails
// because something was there before.
func (m *model) lockPlan(blueprint []byte) (planRecord, error) {
	if m.launch {
		return planRecord{}, errors.New("No project is open yet. Say which project folder this plan is for, and Mr. Code opens it first; the plan is then made and kept inside that project.")
	}
	plan := spec.Parse(string(blueprint))
	if err := plan.Validate(); err != nil {
		return planRecord{}, err
	}
	if text, _, current, ok := m.openPlan(); ok {
		if text == string(blueprint) {
			return current, nil
		}
		if err := m.closePlan("replaced by a newly approved plan"); err != nil {
			return planRecord{}, err
		}
	}
	record := planRecord{ID: plan.ID, Name: planName(string(blueprint), plan), Project: m.root, Approved: time.Now().UTC().Format(time.RFC3339)}
	record.Size, record.SizeFacts, _ = strings.Cut(m.beginText("size"), "\n")
	if change, found := m.plannedChange(); found {
		record.Change, record.Allotted = &change, m.allotted(change)
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return planRecord{}, err
	}
	if err := writeState(m.blueprintPath(), blueprint, false); err != nil {
		return planRecord{}, err
	}
	if err := writeState(m.planPath(), data, false); err != nil {
		return planRecord{}, err
	}
	m.nameFromPlan(blueprint)
	m.writeRecord(fmt.Sprintf("Plan approved: %s (%s)", record.Name, tasksWord(len(plan.Tasks))), "")
	m.noteProgress()
	return record, nil
}

// closePlan files the open plan, with the reason, under closed/. Its recorded
// proof stays where it is, under jobs/<id>, so the filed plan keeps it.
func (m *model) closePlan(reason string) error {
	if err := m.closePlanFiles(reason); err != nil {
		return err
	}
	m.sessionPlan = ""
	m.blueprintLocked = false
	m.board = taskBoard{}
	return nil
}

// closePlanFiles files the open plan and drops what was kept for its work; the
// screen's state is the screen's to change. Work running off the screen's thread closes with it.
func (m *model) closePlanFiles(reason string) error {
	text, plan, record, ok := m.openPlan()
	if !ok {
		return nil
	}
	way := m.wayBeside()
	record.Closed = time.Now().UTC().Format(time.RFC3339)
	record.Reason = reason
	dir := filepath.Join(m.stateDir, "closed", fmt.Sprintf("%s-%s", time.Now().UTC().Format("20060102T150405"), plan.ID[:min(12, len(plan.ID))]))
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	if err := writeState(filepath.Join(dir, "blueprint.md"), []byte(text), true); err != nil {
		return err
	}
	if err := writeState(filepath.Join(dir, "plan.json"), data, true); err != nil {
		return err
	}
	if reason == "proven" {
		m.learnedMoves(plan.ID, spec.Spec{})
	}
	// The study and design belong to the work, and outlive a revised plan.
	if !strings.HasPrefix(reason, "replaced") {
		m.clearBegin()
		// A correction of a plan that is closed corrects nothing any more.
		_ = os.Remove(m.beginPath("study.draft.md"))
		_ = os.Remove(m.beginPath("design.draft.md"))
		if revision, _ := m.ownDraft(); strings.HasPrefix(m.beginText("revision"), plan.ID+"\n") && fileReadable(revision) {
			if err := os.Rename(revision, filepath.Join(dir, "revision.md")); err != nil {
				return err
			}
		}
		_ = os.Remove(m.beginPath("revision"))
		for _, name := range append(slices.Clone(planFacts), workFacts...) {
			_ = os.Remove(m.factPath(name, false))
		}
		if err := errors.Join(m.keepNextDrafts(), m.takeNext(way)); err != nil {
			return err
		}
		// Its name tells a later plan for the same product from new work.
		_ = writeState(m.beginPath("plan.before"), []byte(record.Name), false)
		// Failed checks and the owner's answers were for this work only.
		_ = os.RemoveAll(filepath.Join(m.stateDir, "failed"))
		m.forgetTold()
	}
	for _, path := range []string{m.blueprintPath(), m.planPath(), filepath.Join(m.stateDir, "jobs", plan.ID, "scope-pending")} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	m.dropDataCopies()
	m.writeRecord(fmt.Sprintf("Plan closed: %s (%s)", record.Name, reason), "")
	return nil
}

// planName is the plan's title: its first heading, or its objective, or its
// first task.
func planName(text string, plan spec.Spec) string {
	for _, line := range strings.Split(text, "\n") {
		if title, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok && strings.TrimSpace(title) != "" {
			return strings.TrimSpace(title)
		}
	}
	if objective, _, _ := readSpecSections(text); objective != "" {
		return shortName(objective)
	}
	if len(plan.Tasks) > 0 {
		return shortName(plan.Tasks[0].Name)
	}
	return "Plan"
}

func shortName(text string) string {
	words := strings.Fields(text)
	if len(words) > 8 {
		words = append(words[:8], "…")
	}
	return strings.Join(words, " ")
}
