package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// How big a change is comes from facts, never from how many tasks it has: who
// uses what it changes, what nobody knows yet, and whether it can be undone.
// Mr. Code reads the first from the project; the model says the other two.
const (
	smallChange = "small"
	newWork     = "new"
	largeChange = "large"
)

// changeSize judges a plan and returns the word with the facts behind it, one
// to a line. What could not be found out never makes a change small.
func (m *model) changeSize(ctx context.Context, plan spec.Spec, unknown, undo string) (string, string) {
	var why, facts []string
	var changed, made []string
	for _, task := range plan.Tasks {
		if len(task.Touches) == 0 {
			why = append(why, "Task "+task.ID+" names no files, so what it changes is not known.")
		}
	}
	if m.project == nil {
		why = append(why, "The project could not be read.")
	} else if files, err := m.project.Files(ctx); err != nil {
		why = append(why, "The project could not be read: "+err.Error())
	} else {
		for _, task := range plan.Tasks {
			if len(task.Touches) == 0 {
				continue
			}
			for _, f := range files {
				if task.AllowsPath(f) && !testFile(f) && !slices.Contains(changed, f) {
					changed = append(changed, f)
				}
			}
			for _, area := range task.Touches {
				if !slices.ContainsFunc(files, spec.Task{Touches: []string{area}}.AllowsPath) && !testFile(area) && !slices.Contains(made, area) {
					made = append(made, area)
				}
			}
		}
		uses, err := m.project.UsedBy(ctx, changed, testFile)
		switch {
		case err != nil:
			why = append(why, "Who uses these files could not be read: "+err.Error())
		case len(uses.Direct) > 0:
			line := fmt.Sprintf("%s: %s", usersWord(len(uses.Direct)), someOf(uses.Direct))
			if len(uses.Further) > 0 {
				line += fmt.Sprintf(", and %d more through them", len(uses.Further))
			}
			why = append(why, line+".")
		case len(changed) > 0:
			facts = append(facts, "No other file was found that uses what changes. It is searched by name, so that is not proof.")
		}
		if len(uses.Unread) > 0 {
			why = append(why, "Too large to read for who uses this: "+someOf(uses.Unread)+".")
		}
	}
	// The model's own two answers, marked as its own.
	switch said := strings.Join(strings.Fields(unknown), " "); {
	case said == "":
		why = append(why, "Mr. Code did not say what is still unknown.")
	case !saysNothing(said):
		why = append(why, "Not known yet, says Mr. Code: "+said)
	}
	said := strings.Join(strings.Fields(undo), " ")
	first := strings.ToLower(strings.Trim(strings.SplitN(said+" ", " ", 2)[0], ".,:;"))
	switch {
	case said == "":
		why = append(why, "Mr. Code did not say whether it can be undone.")
	case first == "no" || first == "not" || first == "cannot":
		why = append(why, "Cannot be undone, says Mr. Code: "+said)
	default:
		facts = append(facts, "Can be undone, says Mr. Code: "+said)
	}
	word := smallChange
	if len(made) > len(changed) {
		word = newWork
		facts = append([]string{"Mostly new files: " + someOf(made) + "."}, facts...)
	}
	if len(why) > 0 {
		word = largeChange
	}
	return word, strings.Join(append(why, facts...), "\n")
}

// saysNothing reports an answer that there is nothing unknown.
func saysNothing(said string) bool {
	switch strings.ToLower(strings.Trim(said, ".-— ")) {
	case "none", "nothing", "no", "n/a", "nothing unknown", "no unknowns":
		return true
	}
	return false
}

func usersWord(n int) string {
	if n == 1 {
		return "1 other file uses what changes"
	}
	return fmt.Sprintf("%d other files use what changes", n)
}

// someOf names the first few files of a list.
func someOf(files []string) string {
	if len(files) > 4 {
		return strings.Join(files[:4], ", ") + " …"
	}
	return strings.Join(files, ", ")
}

// sizePath keeps the judgement of the waiting plan for its card.
func (m *model) sizePath() string { return m.beginPath("size") }
