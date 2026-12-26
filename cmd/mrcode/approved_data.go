package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// The data a plan reads is approved with it: every file is recorded as it is
// then. Before each step of the work it is compared, and nothing more runs, or
// is asked of a model, once it is not the data the owner approved.

// changedDataAction is the owner's to answer at every permission level.
const changedDataAction = "Use data that changed after you approved it"

const changedDataRow = "Approved data that changed"

// dataMu guards the record and model.dataNo: Coders work side by side.
var dataMu sync.Mutex

var errDataChanged = errors.New("the approved data is not as you approved it")

type approvedData struct {
	At    string
	Names []string
	Files map[string]tools.Input
}

func (m *model) approvedDataPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "approved-data")
}

// waitingDataPath is the data as the plan's card shows it, until the answer.
func (m *model) waitingDataPath() string { return m.beginPath("approved-data") }

func readApprovedData(path string) (approvedData, bool) {
	var kept approvedData
	data, err := os.ReadFile(path)
	return kept, err == nil && json.Unmarshal(data, &kept) == nil && len(kept.Names) > 0
}

func (m *model) recordData(ctx context.Context, path string, names []string, known map[string]tools.Input) (approvedData, error) {
	files, err := m.project.Inputs(ctx, names, known)
	if err != nil {
		return approvedData{}, err
	}
	kept := approvedData{At: time.Now().UTC().Format(time.RFC3339), Names: names, Files: files}
	return kept, keepData(path, kept)
}

func keepData(path string, kept approvedData) error {
	data, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	return writeState(path, data, false)
}

func (d approvedData) size() string {
	var total int64
	for _, f := range d.Files {
		total += f.Size
	}
	files := "1 file"
	if len(d.Files) != 1 {
		files = fmt.Sprintf("%d files", len(d.Files))
	}
	switch {
	case total >= 1<<30:
		return fmt.Sprintf("%s, %.1f GB", files, float64(total)/(1<<30))
	case total >= 1<<20:
		return fmt.Sprintf("%s, %.1f MB", files, float64(total)/(1<<20))
	}
	return fmt.Sprintf("%s, %.1f KB", files, float64(total)/(1<<10))
}

// dataChanges says what is different, a line for each file.
func dataChanges(was, now map[string]tools.Input) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(was)) {
		switch after, there := now[name]; {
		case !there:
			out = append(out, name+": it is gone")
		case after.Sum != was[name].Sum:
			out = append(out, name+": its content")
		case after.Rights != was[name].Rights:
			out = append(out, name+": who may use it, "+was[name].Rights+" and now "+after.Rights)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(now)) {
		if _, there := was[name]; !there {
			out = append(out, name+": it is new")
		}
	}
	return out
}

// dataFault refuses a plan that does not say which data it reads, names data
// that is not there, or lets a task change it.
func (m *model) dataFault(ctx context.Context, body string, plan spec.Spec, judged changeSize) (map[string]tools.Input, string, error) {
	b := spec.ReadBlueprint(body)
	if kind := observedKinds[m.projectKind()]; judged.Study && !b.SaysData && (kind == "measure" || kind == "either") {
		return nil, "the Design does not say which data this work reads and never changes. Give it a line of its own" + dataLine, nil
	}
	var all map[string]tools.Input
	for _, name := range b.Data {
		for _, task := range plan.Tasks {
			if task.AllowsPath(name) || slices.ContainsFunc(task.Touches, func(p string) bool { return tools.NamedBy([]string{name}, p) }) {
				return nil, fmt.Sprintf("task %s may change %s, which is approved data. A new version of it goes in a file of its own, and the first stays as it is", task.ID, name), nil
			}
		}
		if m.project == nil {
			continue
		}
		files, err := m.project.Inputs(ctx, []string{name}, all)
		if err != nil {
			return nil, "", err
		}
		if len(files) == 0 {
			return nil, "'Approved data' names " + name + ", and no file is there", nil
		}
		if all == nil {
			all = files
		} else {
			maps.Copy(all, files)
		}
	}
	return all, "", nil
}

const dataLine = ": \"- Approved data: `files, folders or patterns`\", or — when it reads none. Mr. Code stops the work when it changes"

// showData records the data for the plan's card and says what the card shows.
func (m *model) showData(ctx context.Context, body, oldPlan string, known map[string]tools.Input) (string, error) {
	names := spec.ReadBlueprint(body).Data
	if len(names) == 0 || m.project == nil {
		if err := os.Remove(m.waitingDataPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return "", nil
	}
	kept, err := m.recordData(ctx, m.waitingDataPath(), names, known)
	if err != nil {
		return "", err
	}
	text := "\nApproved data: " + kept.size() + ", as it is now."
	if was, found := readApprovedData(m.approvedDataPath(oldPlan)); found {
		if changes := dataChanges(was.Files, kept.Files); len(changes) > 0 {
			text += "\nChanged since you last approved it: " + someOf(changes) + "."
		}
	}
	return text, nil
}

// approveData makes the data the card showed the approved data of this plan.
func (m *model) approveData(plan spec.Spec, body string) error {
	names := spec.ReadBlueprint(body).Data
	path := m.approvedDataPath(plan.ID)
	shown, found := readApprovedData(m.waitingDataPath())
	defer os.Remove(m.waitingDataPath())
	switch {
	case len(names) == 0:
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	case found && slices.Equal(shown.Names, names):
		return keepData(path, shown)
	case m.project == nil:
		return nil
	}
	_, err := m.recordData(context.Background(), path, names, nil)
	return err
}

// dataHeld stops the work when the approved data changed and the owner does not
// let it go on. whole reads every file again, whatever its date says.
func (m *model) dataHeld(ctx context.Context, plan spec.Spec, whole bool) error {
	dataMu.Lock()
	defer dataMu.Unlock()
	path := m.approvedDataPath(plan.ID)
	approved, found := readApprovedData(path)
	if m.project == nil {
		return nil
	}
	if !found {
		// A plan approved before its data was recorded is recorded as it starts.
		blueprint, _, _, _ := m.openPlan()
		names := spec.ReadBlueprint(blueprint).Data
		if !whole || len(names) == 0 {
			return nil
		}
		kept, err := m.recordData(ctx, path, names, nil)
		if err == nil {
			m.say("Approved data: " + kept.size() + ", recorded now, as it was not when you approved the plan.")
		}
		return err
	}
	known := approved.Files
	if whole {
		known = nil
	}
	now, err := m.project.Inputs(ctx, approved.Names, known)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("%w: it cannot be read: %v", errDataChanged, err)
	}
	changes := dataChanges(approved.Files, now)
	if len(changes) == 0 {
		if whole {
			m.say("Approved data: " + approved.size() + ", the same as you approved.")
		}
		if maps.Equal(approved.Files, now) {
			return nil
		}
		approved.Files = now // Only the stamps moved.
		return keepData(path, approved)
	}
	detail := strings.Join(changes, "\n")
	if m.dataNo != detail && m.project.ApproveCommand != nil {
		if m.headless {
			m.say("The approved data changed: " + someOf(changes))
		}
		ok, err := m.project.ApproveCommand(ctx, changedDataAction, detail)
		if err == nil && ok {
			m.say("Taken as the approved data from now on: " + someOf(changes))
			approved.Files, approved.At = now, time.Now().UTC().Format(time.RFC3339)
			return keepData(path, approved)
		}
		m.dataNo = detail
	}
	return fmt.Errorf("%w, and nothing more was run: %s. Put it back as it was, or go on with /work and say yes to it as it is now", errDataChanged, someOf(changes))
}

// keptData reports a path that is approved data, which nobody edits.
func (m *model) keptData(planID, path string) bool {
	approved, found := readApprovedData(m.approvedDataPath(planID))
	return found && tools.NamedBy(approved.Names, cmp.Or(path, "."))
}
