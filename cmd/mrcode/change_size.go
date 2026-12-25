package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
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

// changeSize judges a change to these files or folders and returns the word
// with the facts behind it, one to a line. What could not be found out never
// makes a change small.
func (m *model) changeSize(ctx context.Context, areas []string, unknown, undo string) (string, string) {
	var why, facts []string
	var changed, made []string
	if len(areas) == 0 || slices.Contains(areas, "") {
		why = append(why, "Not every file it changes is named, so what it reaches is not known.")
	}
	if m.project == nil {
		why = append(why, "The project could not be read.")
	} else if files, err := m.project.Files(ctx); err != nil {
		why = append(why, "The project could not be read: "+err.Error())
	} else {
		for _, area := range areas {
			if area == "" {
				continue
			}
			there := false
			for _, f := range files {
				if (spec.Task{Touches: []string{area}}).AllowsPath(f) {
					there = true
					if !testFile(f) && !slices.Contains(changed, f) {
						changed = append(changed, f)
					}
				}
			}
			if !there && !testFile(area) && !slices.Contains(made, area) {
				made = append(made, area)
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

// planAreas are the files and folders a plan changes; "" for a task that
// names none.
func planAreas(plan spec.Spec) []string {
	var areas []string
	for _, task := range plan.Tasks {
		if len(task.Touches) == 0 {
			areas = append(areas, "")
		}
		areas = append(areas, task.Touches...)
	}
	return areas
}

// sizePath keeps the judgement of what waits for the owner, for its card.
func (m *model) sizePath() string { return m.beginPath("size") }

// judgeChangeTool gives the model the facts on what it is about to change,
// before it decides how deep the study goes.
func (m *model) judgeChangeTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "judge_change",
			Description: "Before the study: name what this work would change, and Mr. Code reads the project for who depends on it and says how big the change is, with the facts. The owner sees them on the card.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"files":{"type":"array","items":{"type":"string"},"description":"Every file or folder it would change or make"},"unknown":{"type":"string","description":"What you still do not know that could change this work, or none"},"undo":{"type":"string","description":"How this is undone if it is wrong, or no and why it cannot be"}},"required":["files","unknown","undo"],"additionalProperties":false}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct {
				Files         []string
				Unknown, Undo string
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return agent.ToolResult{Content: "Send {\"files\": [\"...\"], \"unknown\": \"...\", \"undo\": \"...\"}.", IsError: true}, nil
			}
			if m.launch {
				return agent.ToolResult{Content: "No project is open. Open the folder the work will be made in with open_project first.", IsError: true}, nil
			}
			size, facts := m.changeSize(ctx, args.Files, args.Unknown, args.Undo)
			if err := writeState(m.sizePath(), []byte(size+"\n"+facts), false); err != nil {
				return agent.ToolResult{Content: "Not saved: " + err.Error(), IsError: true}, nil
			}
			return agent.ToolResult{Content: "This change is " + size + ".\n" + facts + "\nLook hardest where these facts point. Judge it again when they change."}, nil
		},
	}
}
