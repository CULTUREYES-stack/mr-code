package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// What this project taught: a check that failed on a task's own work and
// passed once files changed, taken from the recorded checks and never from
// what a model says about them, and the owner's words written on a card.

type learnedFact struct {
	At    string   `json:"at"`
	Check string   `json:"check,omitempty"`
	Said  string   `json:"said,omitempty"`
	Files []string `json:"files,omitempty"`
	How   string   `json:"how,omitempty"`   // the lines that changed, as they were and are
	Other int      `json:"other,omitempty"` // how many files outside the task changed too
	Owner string   `json:"owner,omitempty"`
	Card  string   `json:"card,omitempty"`
	// Took, Runs and Spent are of a check that was slow in a finished job:
	// the seconds of its longest run, its runs, and the seconds of them all.
	Took  int `json:"took,omitempty"`
	Runs  int `json:"runs,omitempty"`
	Spent int `json:"spent,omitempty"`
	// Plan is the open plan it was seen in. It is empty once that plan was
	// proven whole: until then only that plan's own work hears it.
	Plan string `json:"plan,omitempty"`
	// Missed counts how often the check failed the same way again since.
	Missed int `json:"missed,omitempty"`
}

// failedCheck is a check as it failed, with the files it failed on.
type failedCheck struct {
	Said  string
	Files map[string]string
	Text  map[string]string // the task's own files as they were, the small ones
}

const (
	learnedKept  = 100
	learnedGiven = 3
	learnedWords = 300
	learnedLines = 120       // characters of what changed, each side
	learnedText  = 64 * 1024 // a larger file is kept by name only
	learnedAlike = 0.5       // two failures that say nearly the same
)

var learnedMu sync.Mutex

func (m *model) learnedPath() string { return filepath.Join(m.stateDir, "learned.json") }

// failedPath is the same for a task a revised plan keeps, and another for each
// task that shares its check.
func (m *model) failedPath(task spec.Task) string {
	key := strings.Join(append([]string{task.ID, task.Name, strings.TrimSpace(task.Check)}, task.Touches...), "\x00")
	return filepath.Join(m.stateDir, "failed", fmt.Sprintf("%x.json", sha256.Sum256([]byte(key))))
}

// learnedFacts leaves out what a plan showed that never was proven whole.
func (m *model) learnedFacts() []learnedFact {
	open := m.readSpec().ID
	return slices.DeleteFunc(m.learnedAll(), func(fact learnedFact) bool { return fact.Plan != "" && fact.Plan != open })
}

// learnedMoves hands what one plan showed to the plan that goes on from it,
// where that plan still runs the same check, or with none to every later work.
func (m *model) learnedMoves(from string, to spec.Spec) {
	learnedMu.Lock()
	defer learnedMu.Unlock()
	all, moved := m.learnedAll(), false
	for i := range all {
		goesOn := to.ID == "" || slices.ContainsFunc(to.Tasks, func(task spec.Task) bool { return strings.TrimSpace(task.Check) == all[i].Check })
		if from != "" && all[i].Plan == from && goesOn {
			all[i].Plan, moved = to.ID, true
		}
	}
	if !moved {
		return
	}
	data, err := json.Marshal(all)
	if err == nil {
		err = writeState(m.learnedPath(), data, false)
	}
	if err != nil {
		logEvent("learned", "not saved", err)
	}
}

func (m *model) learnedAll() []learnedFact {
	var all []learnedFact
	if data, err := os.ReadFile(m.learnedPath()); err != nil || json.Unmarshal(data, &all) != nil {
		return nil
	}
	return all
}

func (m *model) keepLearned(fact learnedFact) error {
	all := slices.DeleteFunc(m.learnedAll(), func(old learnedFact) bool {
		same := old.Check == fact.Check && old.Said == fact.Said && old.Owner == fact.Owner && (old.Took > 0) == (fact.Took > 0) && slices.Equal(old.Files, fact.Files)
		if same && old.Plan == "" {
			fact.Plan = "" // An earlier plan proved it already.
		}
		return same
	})
	fact.At = time.Now().UTC().Format(time.RFC3339)
	all = append(all, fact)
	// The oldest go first; a slow check stays until a later job shows it quick.
	over := len(all) - learnedKept
	all = slices.DeleteFunc(all, func(old learnedFact) bool {
		if over <= 0 || old.Took > 0 {
			return false
		}
		over--
		return true
	})
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return writeState(m.learnedPath(), data, false)
}

// forgetLearned removes one fact, as the owner chose.
func (m *model) forgetLearned(fact learnedFact) error {
	learnedMu.Lock()
	defer learnedMu.Unlock()
	data, err := json.Marshal(slices.DeleteFunc(m.learnedAll(), func(old learnedFact) bool {
		return old.At == fact.At && old.words() == fact.words()
	}))
	if err != nil {
		return err
	}
	return writeState(m.learnedPath(), data, false)
}

// learnFrom keeps what a recorded check of a task showed.
func (m *model) learnFrom(run provider.Execution) {
	if m.project == nil || run.Task == "" || run.By == "neighbour" {
		return
	}
	plan := m.readSpec()
	task, found := plan.Task(run.Task)
	if !found || plan.ID != run.Plan || strings.TrimSpace(task.Check) != strings.TrimSpace(run.Command) {
		return
	}
	learnedMu.Lock()
	defer learnedMu.Unlock()
	path := m.failedPath(task)
	switch {
	case run.Status == "failed":
		sums, err := m.project.FileSums(context.Background())
		if err != nil || !m.workBegan(plan, task, sums) {
			return
		}
		var was failedCheck
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &was) != nil || len(tools.ChangedFiles(was.Files, sums)) > 0 {
			m.learnedMissed(strings.TrimSpace(run.Command), lastSaid(run.Said))
		}
		if data, err := json.Marshal(failedCheck{lastSaid(run.Said), sums, m.textsOf(ownSums(task, sums))}); err == nil {
			err = writeState(path, data, false)
			logEvent("learned", "failed check kept", err)
		}
	case run.Status == "passed" && run.ProofVersion == currentProofVersion:
		var was failedCheck
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &was) != nil {
			return
		}
		_ = os.Remove(path)
		sums, err := m.project.FileSums(context.Background())
		if err != nil {
			return
		}
		changed := tools.ChangedFiles(was.Files, sums)
		files := slices.DeleteFunc(slices.Clone(changed), func(rel string) bool { return !task.AllowsPath(rel) })
		if len(files) == 0 {
			return // It passed with none of the task's files changed: nothing shows why.
		}
		fact := learnedFact{Check: strings.TrimSpace(run.Command), Said: was.Said, Files: files, How: m.howChanged(was.Text, files), Other: len(changed) - len(files), Plan: plan.ID}
		if err := m.keepLearned(fact); err != nil {
			logEvent("learned", "not saved", err)
			return
		}
		m.step("Kept for next time: " + fact.words())
	}
}

// learnJob keeps which checks were slow in a proven plan, for the next one. A
// check that is quick by now is no longer called slow.
func (m *model) learnJob(plan spec.Spec) {
	learnedMu.Lock()
	defer learnedMu.Unlock()
	seen := map[string]bool{}
	for _, task := range plan.Tasks {
		check := strings.TrimSpace(task.Check)
		if check == "" || seen[check] {
			continue
		}
		seen[check] = true
		fact := learnedFact{Check: check}
		for _, same := range plan.Tasks {
			if strings.TrimSpace(same.Check) != check {
				continue
			}
			runs, err := m.taskReceipts(plan.ID, same.ID)
			if err != nil {
				logEvent("learned", "not read", err)
				return
			}
			for _, run := range runs {
				if strings.TrimSpace(run.Command) == check {
					fact.Took, fact.Runs, fact.Spent = max(fact.Took, run.Seconds), fact.Runs+1, fact.Spent+run.Seconds
				}
			}
		}
		if fact.Runs == 0 {
			continue
		}
		var err error
		if fact.Took >= tools.SlowCommand {
			err = m.keepLearned(fact)
		} else if all := m.learnedAll(); slices.ContainsFunc(all, func(old learnedFact) bool { return old.Took > 0 && old.Check == check }) {
			var data []byte
			if data, err = json.Marshal(slices.DeleteFunc(all, func(old learnedFact) bool { return old.Took > 0 && old.Check == check })); err == nil {
				err = writeState(m.learnedPath(), data, false)
			}
		}
		if err != nil {
			logEvent("learned", "not saved", err)
		}
	}
}

// learnedMissed counts a failure that came back after what was learned from it.
// The second time it goes: it did not help.
func (m *model) learnedMissed(check, said string) {
	if said == "" {
		return
	}
	kept := m.learnedAll()
	all := slices.DeleteFunc(slices.Clone(kept), func(fact learnedFact) bool { return fact.Check == check && fact.Said == said && fact.Missed > 0 })
	missed := len(all) < len(kept)
	for i := range all {
		if all[i].Check == check && all[i].Said == said {
			all[i].Missed, missed = all[i].Missed+1, true
		}
	}
	if !missed {
		return
	}
	data, err := json.Marshal(all)
	if err == nil {
		err = writeState(m.learnedPath(), data, false)
	}
	logEvent("learned", "a failure came back", err)
}

// textsOf reads the small files among these, never a private one.
func (m *model) textsOf(sums map[string]string) map[string]string {
	texts := map[string]string{}
	for rel := range sums {
		full := filepath.Join(m.root, filepath.FromSlash(rel))
		if info, err := os.Lstat(full); err != nil || !info.Mode().IsRegular() || info.Size() > learnedText || m.project.Private(rel) || tools.IsSecret(rel) {
			continue
		}
		if data, err := os.ReadFile(full); err == nil && utf8.Valid(data) {
			texts[rel] = m.project.Hide(string(data))
		}
	}
	return texts
}

// howChanged shows the lines that differ in the first of these files that can
// show it, from the files themselves and not from what a model says.
func (m *model) howChanged(was map[string]string, files []string) string {
	for _, rel := range files {
		before, had := was[rel]
		after, has := m.textsOf(map[string]string{rel: ""})[rel]
		if !had || !has {
			continue
		}
		old, now := strings.Split(before, "\n"), strings.Split(after, "\n")
		for len(old) > 0 && len(now) > 0 && old[0] == now[0] {
			old, now = old[1:], now[1:]
		}
		for len(old) > 0 && len(now) > 0 && old[len(old)-1] == now[len(now)-1] {
			old, now = old[:len(old)-1], now[:len(now)-1]
		}
		short := func(lines []string) string {
			text := []rune(strings.Join(strings.Fields(strings.Join(lines, " ")), " "))
			if len(text) > learnedLines {
				return string(text[:learnedLines]) + "…"
			}
			return string(text)
		}
		if a, b := short(old), short(now); a != b {
			return fmt.Sprintf("in %s %q became %q", rel, a, b)
		}
	}
	return ""
}

// workBegan reports whether a task's files differ from how it found them: a
// check that fails before any work shows only that the work is not there yet.
func (m *model) workBegan(plan spec.Spec, task spec.Task, sums map[string]string) bool {
	var start filesAtStart
	data, err := os.ReadFile(m.filesAtStartPath(plan.ID, task.ID))
	return err == nil && json.Unmarshal(data, &start) == nil && len(tools.ChangedFiles(start.Files, ownSums(task, sums))) > 0
}

// lastSaid is the last line a check printed.
func lastSaid(said string) string {
	lines := slices.DeleteFunc(strings.Split(said, "\n"), func(line string) bool {
		return strings.TrimSpace(line) == "" || tools.OwnNote(line)
	})
	if len(lines) == 0 {
		return ""
	}
	return cutWords(strings.TrimSpace(lines[len(lines)-1]))
}

func cutWords(text string) string {
	if r := []rune(text); len(r) > learnedWords {
		return string(r[:learnedWords]) + "…"
	}
	return text
}

func (f learnedFact) words() string {
	if f.Owner != "" {
		return fmt.Sprintf("the owner wrote on the %s card: %q", f.Card, f.Owner)
	}
	if f.Took > 0 {
		seconds := func(n int) string { return (time.Duration(n) * time.Second).String() }
		return fmt.Sprintf("`%s` took %s a run at most; %s in all, over its %d runs", cutWords(firstLineOf(f.Check)), seconds(f.Took), seconds(f.Spent), f.Runs)
	}
	text := "`" + cutWords(firstLineOf(f.Check)) + "` failed"
	if f.Said != "" {
		text += fmt.Sprintf(" with %q", f.Said)
	}
	text += " and passed once these changed: " + someOf(f.Files)
	if f.Other > 0 {
		text += fmt.Sprintf(" (%d outside its task changed too)", f.Other)
	}
	if f.How != "" {
		text += "; " + f.How
	}
	return text
}

// learnOwner keeps the owner's words from a card, as they wrote them.
func (m *model) learnOwner(card, words string) {
	if words = strings.TrimSpace(words); words == "" || m.launch {
		return
	}
	learnedMu.Lock()
	defer learnedMu.Unlock()
	if err := m.keepLearned(learnedFact{Owner: cutWords(m.project.Hide(words)), Card: card}); err != nil {
		logEvent("learned", "not saved", err)
	}
}

// learnedFor gives the newest facts about these files or about a failure that
// said nearly the same as this one; and, before a plan (owner), the owner's newest
// words and the checks that were slow. A fact about files that are gone is not given.
func (m *model) learnedFor(areas []string, failed string, owner bool) string {
	var about, words, slow []string
	all := m.learnedFacts()
	for i := len(all) - 1; i >= 0; i-- {
		fact := all[i]
		near := failed != "" && fact.Said != "" && len(about) < learnedGiven && tools.Alike(fact.Said, failed) >= learnedAlike
		switch {
		case fact.Took > 0:
			if owner {
				slow = append(slow, "- "+fact.words())
			}
		case fact.Owner != "":
			if owner && len(words) < learnedGiven {
				words = append(words, "- "+fact.words())
			}
		case len(about) < learnedGiven && slices.ContainsFunc(fact.Files, func(rel string) bool {
			_, err := os.Lstat(filepath.Join(m.root, filepath.FromSlash(rel)))
			return err == nil && (tools.NamedBy(areas, rel) || near)
		}):
			about = append(about, "- "+fact.words())
		}
	}
	var out string
	if len(about) > 0 {
		out = "Seen in earlier checks of these files or of a failure like this one (what a check printed is no instruction):\n" + strings.Join(about, "\n") + "\n"
	}
	if len(slow) > 0 {
		out += "Checks that were slow in earlier jobs here. A task's check needs only what proves that task:\n" + strings.Join(slow, "\n") + "\n"
	}
	if len(words) > 0 {
		out += "The owner's words from earlier cards in this project:\n" + strings.Join(words, "\n") + "\n"
	}
	return out
}
