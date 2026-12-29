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

// putDataBackAction offers the kept copy when the owner says no to the change.
const putDataBackAction = "Put the approved data back from its copy"

// dataCopyMB is the most a copy of approved data may take where the disk
// cannot share it with the data itself; 0 keeps no copy.
var dataCopyMB = 1024

const changedDataRow = "Approved data that changed"

// dataMu guards the record and model.dataNo: Coders work side by side.
var dataMu sync.Mutex

var errDataChanged = errors.New("the approved data is not as you approved it")

type approvedData struct {
	At    string
	Names []string
	Files map[string]tools.Input
	// NoCopy says why no copy is kept, when none is.
	NoCopy string
	// Places is where each name really was, so nothing is put back elsewhere.
	Places map[string]string
}

// dataCopies holds the copies by the sum of their content, for the plan that
// is open and the one that waits.
func (m *model) dataCopies() string { return filepath.Join(m.stateDir, "data-copies") }

// dataAside holds what was replaced when the owner had the data put back.
func (m *model) dataAside() string { return filepath.Join(m.stateDir, "data-set-aside") }

func (m *model) copyData(ctx context.Context, kept *approvedData) {
	kept.NoCopy, kept.Places = "", m.project.InputPlaces(kept.Names)
	if dataCopyMB <= 0 {
		kept.NoCopy = "data_copy_mb in /settings is 0"
	} else if err := m.project.KeepInputs(ctx, m.dataCopies(), kept.Files, int64(dataCopyMB)<<20); err != nil {
		kept.NoCopy = err.Error()
	}
}

// dropDataCopies removes the copies no record needs any more.
func (m *model) dropDataCopies() {
	needed := map[string]bool{}
	records := []string{m.waitingDataPath(), m.workPath("approved-data", true)}
	if _, plan, _, open := m.openPlan(); open {
		records = append(records, m.approvedDataPath(plan.ID))
	}
	for _, path := range records {
		if kept, _ := readApprovedData(path); kept.NoCopy == "" {
			for _, file := range kept.Files {
				needed[file.Sum] = true
			}
		}
	}
	copies, _ := os.ReadDir(m.dataCopies())
	for _, file := range copies {
		if !needed[file.Name()] {
			_ = os.Remove(filepath.Join(m.dataCopies(), file.Name()))
		}
	}
	_ = os.Remove(m.dataCopies()) // Only when it is empty.
}

func (d approvedData) copied() string {
	if d.NoCopy != "" {
		return " No copy of it is kept: " + d.NoCopy + "."
	}
	return " A copy is kept until the plan closes."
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
	m.copyData(ctx, &kept)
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
	if kind := observedKinds[m.projectKind()]; (judged.Study || judged.Consequential()) && !b.SaysData && !b.IsFix() && (kind == "measure" || kind == "either") {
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
	defer m.dropDataCopies()
	shown := m.workPath("approved-data", m.forNext("plan"))
	names := spec.ReadBlueprint(body).Data
	if len(names) == 0 || m.project == nil {
		if err := os.Remove(shown); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return "", nil
	}
	kept, err := m.recordData(ctx, shown, names, known)
	if err != nil {
		return "", err
	}
	text := "\n" + dataShown + ": " + kept.size() + ", as it is now." + kept.copied()
	if was, found := readApprovedData(m.approvedDataPath(oldPlan)); found {
		if changes := dataChanges(was.Files, kept.Files); len(changes) > 0 {
			text += "\n" + dataChanged + ": " + someOf(changes) + "."
		}
	}
	return text, nil
}

// approveData makes the data the card showed the approved data of this plan.
func (m *model) approveData(plan spec.Spec, body string) error {
	names := spec.ReadBlueprint(body).Data
	path := m.approvedDataPath(plan.ID)
	shown, found := readApprovedData(m.waitingDataPath())
	defer func() {
		_ = os.Remove(m.waitingDataPath())
		m.dropDataCopies()
	}()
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
func (m *model) dataHeld(ctx context.Context, plan spec.Spec, whole bool, again ...bool) error {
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
			m.say("Approved data: " + kept.size() + ", recorded now, as it was not when you approved the plan." + kept.copied())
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
		if whole && len(again) == 0 {
			m.step("Approved data: " + approved.size() + ", the same as you approved.")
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
			approved.Files, approved.At = now, time.Now().UTC().Format(time.RFC3339)
			m.copyData(ctx, &approved)
			m.step("Taken as the approved data from now on: " + someOf(changes) + "." + approved.copied())
			err := keepData(path, approved)
			m.dropDataCopies()
			return err
		}
		if err == nil && ctx.Err() == nil && !m.headless && m.canPutBack(approved) {
			aside := filepath.Join(m.dataAside(), time.Now().UTC().Format("20060102T150405.000"))
			if ok, err = m.project.ApproveCommand(ctx, putDataBackAction, detail+"\nWhat is there now is kept in "+aside); err == nil && ok {
				return m.putDataBack(ctx, path, aside, approved, now)
			}
		}
		m.dataNo = detail
	}
	return fmt.Errorf("%w, and nothing more was run: %s. Put it back as it was, or go on with /work and say yes to it as it is now", errDataChanged, someOf(changes))
}

// canPutBack is true when every copy is there and each name still leads to the
// place it did when the data was approved.
func (m *model) canPutBack(approved approvedData) bool {
	for name, place := range m.project.InputPlaces(approved.Names) {
		if approved.Places[name] != place {
			return false
		}
	}
	for _, file := range approved.Files {
		if _, err := os.Stat(filepath.Join(m.dataCopies(), file.Sum)); err != nil {
			return false
		}
	}
	return approved.NoCopy == ""
}

func (m *model) putDataBack(ctx context.Context, path, aside string, approved approvedData, now map[string]tools.Input) error {
	if err := m.project.PutBackInputs(ctx, m.dataCopies(), aside, approved.Files, now); err != nil {
		return fmt.Errorf("%w, and it could not all be put back: %v. What was replaced is in %s", errDataChanged, err, aside)
	}
	back, err := m.project.Inputs(ctx, approved.Names, nil)
	if err != nil {
		return err
	}
	if left := dataChanges(approved.Files, back); len(left) > 0 {
		return fmt.Errorf("%w after it was put back: %s", errDataChanged, someOf(left))
	}
	approved.Files = back
	said := "The approved data is back as you approved it."
	if _, err := os.Stat(aside); err == nil {
		said += " What was there is kept in " + aside
	}
	m.say(said)
	return keepData(path, approved)
}

// keptData reports a path that is approved data, which nobody edits.
func (m *model) keptData(planID, path string) bool {
	approved, found := readApprovedData(m.approvedDataPath(planID))
	return found && tools.NamedBy(approved.Names, cmp.Or(path, "."))
}
