package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// How big a change is comes from facts, never from how many tasks it has: who
// uses what it changes, what nobody knows yet, and whether it can be undone.
// Mr. Code reads the first from the project; the model says the other two.
const (
	smallChange = "small"
	newWork     = "new"
	largeChange = "large"
)

// readUsesFor is how long the project is read for who uses a change.
const readUsesFor = 20 * time.Second

// answers is a list a model may also send as one line.
type answers []string

func (a *answers) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil // not said
	}
	var one string
	if json.Unmarshal(data, &one) == nil {
		*a = answers{one}
		return nil
	}
	return json.Unmarshal(data, (*[]string)(a))
}

// saidOfChange is what only the model can say of a change; nil is not said.
type saidOfChange struct {
	Unknown answers `json:"unknown"`
	CanUndo *bool   `json:"can_undo"`
	Undo    string  `json:"undo"`
	Faster  bool    `json:"faster"`
	// owner marks a plan the owner wrote: nobody was asked these.
	owner bool
}

const saidFields = `"unknown":{"type":"array","items":{"type":"string"},"description":"What you still do not know that could change this; empty if nothing"},"can_undo":{"type":"boolean","description":"All of it, data included, can be put back"},"undo":{"type":"string","description":"How, or why not"},"faster":{"type":"boolean","description":"It is asked for to make something faster"}`

// changeSize is the judgement of one change: the word, the facts behind it,
// one to a line, and whether they call for a study. Who uses a change makes it
// large; what is new, unknown or cannot be undone is what has to be studied.
type changeSize struct {
	Size, Facts string
	Study       bool
	// The facts on their own, for what the study must find out: files that
	// exist change, new ones are made, something is unknown, it cannot be
	// undone; and who uses it.
	Changes, Makes, Unknown, Lasting bool
	// Faster is work asked for to gain speed: it is measured.
	Faster bool `json:",omitempty"`
	Uses   []string
	// Reach names every user found and how it was found, for the model.
	Reach string `json:"-"`
}

// Consequential is a change others rely on, nobody knows yet or that cannot be
// taken back.
func (c changeSize) Consequential() bool { return c.Unknown || c.Lasting || len(c.Uses) > 0 }

// card is the judgement as the owner reads it: the word, then its facts.
func (c changeSize) card() string {
	return c.Size + "\n" + c.Facts
}

// The facts the owner reads before a yes begin with these.
const (
	cannotUndo  = "Cannot be undone"
	notKnown    = "Not known yet"
	dataShown   = "Approved data"
	dataChanged = "Changed since you last approved it"
)

// judgeChange judges a change to these files or folders. What could not be
// found out never makes it small, and a longer list never makes it smaller.
func (m *model) judgeChange(ctx context.Context, areas []string, said saidOfChange) changeSize {
	var why, facts []string
	var changed, made []string
	study := func(line string) { why = append(why, line) }
	var judged changeSize
	uses := ""
	if len(areas) == 0 || slices.Contains(areas, "") {
		study("Not every file it changes is named, so what it reaches is not known.")
	}
	if m.project == nil {
		study("The project could not be read.")
	} else if files, err := m.project.Files(ctx); err != nil {
		study("The project could not be read: " + err.Error())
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
		reading, stop := context.WithTimeout(ctx, readUsesFor)
		found, err := m.project.UsedBy(reading, changed, testFile)
		stop()
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			study("The project is too large to read for who uses this, so that is not known.")
		case err != nil:
			study("Who uses these files could not be read: " + err.Error())
		case len(found.Direct) > 0:
			judged.Uses = found.Direct
			uses = usersWord(len(found.Direct)) + ": " + someOf(found.Direct)
			if len(found.Further) > 0 {
				uses += fmt.Sprintf(", and %d more through them: %s", len(found.Further), someOf(found.Further))
			}
			uses += "."
			var seen, named []string
			for _, c := range found.Callers {
				if c.Read {
					named = append(named, c.String())
				} else {
					seen = append(seen, c.String())
				}
			}
			if len(seen) > 0 {
				uses += "\nSeen in the code by its language server: " + someOf(seen) + "."
			}
			if len(named) > 0 {
				uses += "\nFound in the code by its name: " + someOf(named) + "."
			}
		case len(changed) > 0:
			facts = append(facts, "No other file was found that uses what changes. It is searched by name, so that is not proof.")
		}
		if len(found.Stands) > 0 {
			facts = append(facts, "What changes uses: "+someOf(found.Stands)+".")
		}
		facts = append(facts, found.Notes...)
		judged.Reach = reachText(found)
		if len(found.Unread) > 0 {
			study("Too large to read for who uses this: " + someOf(found.Unread) + ".")
		}
	}
	for _, f := range changed {
		if what := buildNames[strings.ToLower(filepath.Base(f))]; what != "" {
			study(f + " names what the whole project stands on, so everything built from it can change.")
		}
	}
	// The model's own answers, marked as its own.
	if said.Unknown == nil && !said.owner {
		study("Not said: what is still unknown.")
	}
	for _, unknown := range said.Unknown {
		if unknown = strings.Join(strings.Fields(unknown), " "); !saysNothing(unknown) {
			judged.Unknown = true
			study(notKnown + ": " + unknown)
		}
	}
	undo := strings.Join(strings.Fields(said.Undo), " ")
	switch {
	case said.CanUndo == nil && said.owner:
	case said.CanUndo == nil:
		study("Not said: whether it can be undone.")
	case !*said.CanUndo:
		judged.Lasting = true
		study(cannotUndo + ": " + undo)
	default:
		facts = append(facts, strings.TrimSuffix("Can be undone: "+undo, ": "))
	}
	judged.Size, judged.Study = smallChange, len(why)+len(made) > 0
	judged.Changes, judged.Makes, judged.Faster = len(changed) > 0, len(made) > 0, said.Faster
	if len(made) > 0 {
		judged.Size = newWork
		facts = append([]string{"Makes new files: " + someOf(made) + "."}, facts...)
	}
	if uses != "" {
		facts = append([]string{uses}, facts...)
	}
	if len(why) > 0 || uses != "" {
		judged.Size = largeChange
	}
	judged.Facts = strings.Join(append(why, facts...), "\n")
	return judged
}

// saysNothing reports an answer that there is nothing unknown.
func saysNothing(said string) bool {
	switch strings.ToLower(strings.Trim(said, ".-— ")) {
	case "", "none", "nothing", "no", "n/a", "nothing unknown", "no unknowns":
		return true
	}
	return false
}

// usersWord counts the files that name a change. A build file may name only
// its folder.
func usersWord(n int) string {
	if n == 1 {
		return "1 file names what changes, or its folder"
	}
	return fmt.Sprintf("%d files name what changes, or its folder", n)
}

// someOf names the first few files of a list.
func someOf(files []string) string {
	if len(files) > 4 {
		return strings.Join(files[:4], ", ") + " …"
	}
	return strings.Join(files, ", ")
}

// reachShown is how many users the model reads by name; the rest are counted.
const reachShown = 40

// placesShown is how many places of one file are told, so that one file does
// not push out the others.
const placesShown = 3

// reachText is every user found, the surest first, each with how it was found.
func reachText(found tools.Uses) string {
	var lines, rest []string
	places := map[string]int{}
	for _, c := range found.Callers {
		places[c.File]++
	}
	// Every file once first, then more places in them.
	seen := map[string]int{}
	for _, c := range found.Callers {
		line := c.String() + " (language server)"
		if c.Read {
			line = c.String() + " (syntax tree, by name)"
		}
		switch seen[c.File]++; {
		case seen[c.File] == 1:
			if more := places[c.File] - placesShown; more > 0 {
				line += fmt.Sprintf(", and %d more places in it", more)
			}
			lines = append(lines, line)
		case seen[c.File] <= placesShown:
			rest = append(rest, line)
		}
	}
	for _, group := range []struct {
		files []string
		how   string
	}{{found.Direct, " (by name)"}, {found.Further, " (through those, by name)"}} {
		for _, f := range group.files {
			if seen[f] == 0 {
				lines = append(lines, f+group.how)
			}
		}
	}
	lines = append(lines, rest...)
	if len(lines) == 0 {
		return ""
	}
	if more := len(lines) - reachShown; more > 0 {
		lines = append(lines[:reachShown], fmt.Sprintf("and %d more", more))
	}
	return "\nWho it reaches:\n- " + strings.Join(lines, "\n- ")
}

// usersOf tells the one who builds a task who else uses the files it changes.
func (m *model) usersOf(ctx context.Context, task spec.Task) string {
	if m.project == nil {
		return ""
	}
	files, err := m.project.Files(ctx)
	if err != nil {
		return ""
	}
	files = slices.DeleteFunc(files, func(f string) bool { return testFile(f) || !task.AllowsPath(f) })
	if len(files) == 0 {
		return ""
	}
	reading, stop := context.WithTimeout(ctx, readUsesFor)
	defer stop()
	found, err := m.project.UsedBy(reading, files, testFile)
	if err != nil {
		return "\nWho else uses these files could not be read: look before you change what others may call.\n"
	}
	reach, gaps := reachText(found), found.Gaps
	if len(found.Unread) > 0 {
		gaps = append(gaps, "Too large to read for who uses this: "+someOf(found.Unread)+".")
	}
	keep := ""
	if reach != "" {
		keep = "\nEach of them must keep getting what it gets today, unless the task says otherwise.\n"
	}
	if len(gaps) > 0 {
		reach += "\n" + strings.Join(gaps, "\n")
	}
	return reach + keep
}

// namesUser reports whether a text names a file that uses what changes.
func namesUser(judged changeSize, text string) bool {
	return slices.ContainsFunc(judged.Uses, func(file string) bool { return strings.Contains(text, file) })
}

// usersFault holds a plan that changes what others use to saying what they
// keep getting: in a condition that names one, or under what is left out.
func usersFault(b spec.Blueprint, judged changeSize) string {
	if len(judged.Uses) == 0 {
		return ""
	}
	names := func(text string) bool { return namesUser(judged, text) }
	for _, c := range b.Conditions() {
		if names(c.Text + " " + c.Because) {
			return ""
		}
	}
	if slices.ContainsFunc(slices.Concat(b.NotInPlan, b.Findings, b.Located, b.Stays), names) {
		return ""
	}
	if b.IsFix() {
		return "Stays as it is does not say what those who use this keep getting (" + someOf(judged.Uses) + ")"
	}
	return "no condition says what those who use this keep getting (" + someOf(judged.Uses) + "). Add one, such as \"- **C1** WHEN <they use it> THEN <what they get today> because: `" + judged.Uses[0] + "` uses it proof: 1\", or say why not under \"Not in this plan\""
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

// kindFirst reminds that part of the study follows from the project's kind.
func kindFirst(kind string) string {
	if kind != "" {
		return ""
	}
	return "\nRecord the project kind with set_project_kind: it gives you the shape of the study."
}

// judgeChangeTool gives the model the facts on what it is about to change,
// before it decides how deep the study goes.
func (m *model) judgeChangeTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "judge_change",
			Description: "Name what the work would change. You get who uses it and what to find out.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"files":{"type":"array","items":{"type":"string"},"description":"Files or folders it changes or makes"},"know_how":{"type":"string","description":"The know-how it needs, in English words: finds what you have for it"},` + saidFields + `},"required":["files","unknown","can_undo","undo"],"additionalProperties":false}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct {
				Files   answers
				KnowHow string `json:"know_how"`
				saidOfChange
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return agent.ToolResult{Content: "Send {\"files\": [\"...\"], \"unknown\": [], \"can_undo\": true, \"undo\": \"...\"}.", IsError: true}, nil
			}
			if m.launch {
				return agent.ToolResult{Content: "No project is open. Open the folder the work will be made in with open_project first.", IsError: true}, nil
			}
			judged := m.judgeChange(ctx, args.Files, args.saidOfChange)
			if err := errors.Join(m.keepJudged(judged), m.awaitOwner(args.Files)); err != nil {
				return agent.ToolResult{Content: "Not saved: " + err.Error(), IsError: true}, nil
			}
			near := ""
			if judged.Makes && m.project != nil {
				near = m.project.Closest(ctx, args.KnowHow+" "+strings.Join(args.Files, " "))
			}
			return agent.ToolResult{Content: "This change is " + judged.Size + ".\n" + judged.Facts + judged.Reach + near + kindFirst(m.projectKind()) + m.needsNow() + m.studyMethod() + "\n" + m.knowHow(args.KnowHow) + m.learnedFor(args.Files, "", true)}, nil
		},
	}
}
