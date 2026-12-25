package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// Every study takes the same seven steps, whatever the project. How deep it
// goes is not the model's choice: what it must find out follows from the kind
// of project and from the facts of the change, the same with or without the
// owner at the screen.

const lookedInto = "How it was looked into"

// studyShape is the seven steps, in the words the owner reads.
const studyShape = "# Short name\n" +
	"## What you want\nIn the owner's terms: what must be true when it is done, and what must not change.\n" +
	"## What it is made of\nIts parts, and who or what meets each.\n" +
	"## What matters most\nThe wrong assumption that would cost most, first.\n" +
	"## " + lookedInto + "\n- What you ran, opened or read for it: the `command`, `file` or address.\n" +
	"## What was found\n- **Name:** a line for each thing judge_change says it must find out, with its source, or None and why.\n" +
	"## What follows\nGo on, look further into a named thing, or wait for the owner; and what would change this.\n" +
	"## Still open for you\n- Questions only the owner can answer, or None."

// shortStudy is the same study inside the plan of a change that has no study
// of its own.
const shortStudy = "\n- A plan without an approved study begins with \"## Study\": the same seven, one short line each, as \"- **What you want:** ...\", and a line for each thing it must find out."

// studyNeed is one thing a study must find out. A sourced one names the
// command, file or address it came from.
type studyNeed struct {
	name, ask string
	sourced   bool
}

// kindNeeds are what each kind of project must find out before something new,
// unknown or lasting is designed in it.
var kindNeeds = map[string][]studyNeed{
	"app": {
		{"The people and their pains", "each kind of person who will use it, and what hurts them today", false},
		{"Similar products", "what they do well and what their users miss", true},
	},
	"service": {
		{"Who calls it", "each caller, and what it relies on", true},
		{"When a part fails", "what each caller gets then", false},
	},
	"data": {
		{"The data itself", "a real sample: its shape, gaps and size", true},
		{"Who reads the result", "and what they rely on in it", false},
	},
	"calculation": {
		{"Results known to be right", "to compare with, and where they come from", true},
		{"How exact it must be", "and for which inputs", false},
	},
	"ML": {
		{"Measured today", "the number now, with the model, data and machine it was measured on", true},
		{"What may vary", "between two runs, and what must stay the same", false},
	},
	"library": {
		{"What it promises its callers", "the names and behavior they build on", true},
		{"Versions it must work with", "of the language and of what it stands on", true},
	},
	"mixed": {
		{"The people and their pains", "each kind of person who will use it, and what hurts them today", false},
		{"Where the parts meet", "what one hands the other, and what happens when it does not arrive", true},
	},
}

// studyNeeds are what the study of this change must find out.
func studyNeeds(judged changeSize, kind string) []studyNeed {
	var needs []studyNeed
	if judged.Changes {
		needs = append(needs, studyNeed{"How it is today", "see it happen with try_in_copy, or read the place", true})
	}
	if len(judged.Uses) > 0 {
		needs = append(needs, studyNeed{"Who uses it", "what each must keep getting", true})
	}
	if judged.Unknown {
		needs = append(needs, studyNeed{"What was not known", "the answer and how you got it, or why only the owner can say", false})
	}
	if judged.Lasting {
		needs = append(needs, studyNeed{"If it goes wrong", "what is lost, and what is kept first", false})
	}
	if judged.Makes {
		needs = append(needs,
			studyNeed{"What already exists", "here and in what it connects to, so nothing is built twice", true},
			studyNeed{"Versions today", "of what it stands on, looked up now", true})
	}
	if judged.Study {
		needs = append(needs, kindNeeds[kind]...)
	}
	return needs
}

// needsText lists what has to be found out, for the model.
func needsText(needs []studyNeed) string {
	if len(needs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nIts study must find out:")
	for _, need := range needs {
		b.WriteString("\n- **" + need.name + ":** " + need.ask)
	}
	return b.String()
}

var studyLine = regexp.MustCompile(`^\s*(?:#{2,}\s+|[-*•]\s+\*\*)([^:*#]+?)\s*:?\s*(?:\*\*\s*:?\s*(.*))?$`)

// studyParts reads a study in either shape: headings, or one line for each.
func studyParts(text string, names []string) map[string]string {
	parts, name := map[string]string{}, ""
	for _, line := range strings.Split(text, "\n") {
		if m := studyLine.FindStringSubmatch(line); m != nil {
			known := ""
			for _, want := range names {
				if strings.EqualFold(want, strings.TrimSpace(m[1])) {
					known = want
				}
			}
			if known != "" {
				name = known
				parts[name] += m[2] + "\n"
				continue
			}
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				name = ""
				continue
			}
		}
		if name != "" {
			parts[name] += line + "\n"
		}
	}
	return parts
}

// studyFault says what a study still lacks, or nil.
func studyFault(text string, needs []studyNeed) error {
	names := append([]string{}, beginParts["study"].sections...)
	for _, need := range needs {
		names = append(names, need.name)
	}
	parts := studyParts(text, names)
	none := func(body string) bool {
		return strings.HasPrefix(strings.ToLower(strings.TrimLeft(body, "-* \n")), "none")
	}
	var missing, unsourced []string
	for _, name := range beginParts["study"].sections {
		// The findings may be nothing but their own named lines.
		if strings.TrimSpace(parts[name]) == "" && !(name == "What was found" && len(needs) > 0) {
			missing = append(missing, name)
		}
	}
	for _, need := range needs {
		switch body := strings.TrimSpace(parts[need.name]); {
		case body == "":
			missing = append(missing, need.name+" ("+need.ask+")")
		case need.sourced && !none(body) && !sourceMark.MatchString(body):
			unsourced = append(unsourced, need.name)
		}
	}
	if body := parts[lookedInto]; strings.TrimSpace(body) != "" && !sourceMark.MatchString(body) {
		unsourced = append(unsourced, lookedInto)
	}
	var faults []string
	if len(missing) > 0 {
		faults = append(faults, "it lacks: "+strings.Join(missing, "; "))
	}
	if len(unsourced) > 0 {
		faults = append(faults, "it names no source for: "+strings.Join(unsourced, "; ")+". Look it up now and give the `command`, `file` or address, or begin it with None and say why")
	}
	if len(faults) > 0 {
		return errors.New(strings.Join(faults, ". And "))
	}
	return nil
}

func (m *model) judgedPath() string { return m.beginPath("judged.json") }

// judgedChange is the last judgement the study rests on.
func (m *model) judgedChange() (judged changeSize, found bool) {
	err := json.Unmarshal([]byte(m.beginText("judged.json")), &judged)
	return judged, err == nil
}

// keepJudged saves it for the study and its card.
func (m *model) keepJudged(judged changeSize) error {
	data, err := json.Marshal(judged)
	if err != nil {
		return err
	}
	if err := writeState(m.judgedPath(), data, false); err != nil {
		return err
	}
	return writeState(m.sizePath(), []byte(judged.card()), false)
}

// contradicted says which fact the approved study rests on is not so, now
// that the plan names its files. Only facts are compared, never words.
func contradicted(study, now changeSize) string {
	switch {
	case len(study.Uses) == 0 && len(now.Uses) > 0:
		return "it rests on nothing else using what changes, and " + usersWord(len(now.Uses)) + ": " + someOf(now.Uses)
	case !study.Lasting && now.Lasting:
		return "it rests on a change that can be undone, and this one cannot"
	}
	return ""
}

// reopenStudy takes back the study, and the design drawn from it, when a fact
// they rest on turns out wrong. The owner approves the corrected one.
func (m *model) reopenStudy(why string, now changeSize) error {
	for _, kind := range []string{"design", "study"} {
		err := os.Rename(m.beginPath(kind+".md"), m.beginPath(kind+".before.md"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	_ = os.Remove(m.beginPath("skipped"))
	if err := writeState(m.beginPath("reopened"), []byte(why), false); err != nil {
		return err
	}
	logEvent("study", "open again: "+why, nil)
	return m.keepJudged(now)
}

// studyHolds says why the study under a plan does not carry it, or "": the
// approved one rests on a fact that is not so, or, when nobody approved one,
// the plan's own short study lacks something.
func (m *model) studyHolds(body string, judged changeSize) (string, error) {
	if _, _, _, open := m.openPlan(); open {
		return "", nil
	}
	if m.beginText("study.md") != "" {
		before, found := m.judgedChange()
		why := contradicted(before, judged)
		if !found || why == "" {
			return "", nil
		}
		if err := m.reopenStudy(why, judged); err != nil {
			return "", err
		}
		return "the study the owner approved is open again: " + why + ". Look into that, tell the owner what it changes, and send the corrected study with propose_study" + m.needsNow(), nil
	}
	if judged.Study && m.projectKind() == "" {
		return "no project kind is recorded yet, and it decides part of what the study must find out. Read the facts and record it with set_project_kind first", nil
	}
	if err := studyFault(studyPart(body), studyNeeds(judged, m.projectKind())); err != nil {
		return fmt.Sprintf("nobody has approved a study, so the plan holds a short one under \"## Study\", and %v. One line for each: - **Name:** ... for %s", err, strings.Join(beginParts["study"].sections, ", ")), nil
	}
	return "", nil
}

const tryInCopy = "try_in_copy"

// tryInCopyTool lets a study see for itself: a command runs in a copy that is
// thrown away, for no longer than it says, and Mr. Code notes what happened.
func (m *model) tryInCopyTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        tryInCopy,
			Description: "For the study: run a command in a copy of the project that is thrown away, to see how it is today, reproduce a fault or measure. The project itself stays as it is.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"seconds":{"type":"integer","description":"The longest it may take"}},"required":["command","seconds"],"additionalProperties":false}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			refuse := func(why string) (agent.ToolResult, error) { return agent.ToolResult{Content: why, IsError: true}, nil }
			var args struct {
				Command string
				Seconds int
			}
			if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Command) == "" || args.Seconds <= 0 {
				return refuse("Send the command and the most seconds it may take.")
			}
			if m.launch || m.project == nil || m.project.ApproveCommand == nil {
				return refuse("No project is open to copy.")
			}
			command := m.project.PlainCommand(args.Command)
			if ok, err := m.project.ApproveCommand(ctx, "Run command", "In a copy that is thrown away, for at most "+fmt.Sprint(args.Seconds)+" seconds\nWorking directory: "+m.root+"\nCommand: "+command); err != nil {
				return agent.ToolResult{}, err
			} else if !ok {
				return refuse("Not run: the owner did not allow it.")
			}
			dir, done, err := m.project.Copy(ctx)
			if err != nil {
				return refuse("Not run: no copy could be made: " + err.Error())
			}
			defer done()
			limited, stop := context.WithTimeout(ctx, time.Duration(args.Seconds)*time.Second)
			defer stop()
			result, runErr := m.project.RunInCopy(limited, dir, command)
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			ended := "did not run to its end"
			switch run := result.Execution; {
			case limited.Err() != nil:
				ended = fmt.Sprintf("stopped after its %d seconds", args.Seconds)
			case run != nil && run.ExitCode != nil:
				ended = fmt.Sprintf("exit %d", *run.ExitCode)
			case runErr != nil:
				result.Content += "\n" + runErr.Error()
			}
			result.Content = m.project.Hide(result.Content) + "\nIn a copy, now thrown away: " + ended + "."
			if judged, found := m.judgedChange(); found {
				judged.Tried = append(judged.Tried, "Tried in a copy: `"+strings.Join(strings.Fields(m.project.Hide(command)), " ")+"`, "+ended+".")
				if err := m.keepJudged(judged); err != nil {
					return agent.ToolResult{}, err
				}
			}
			// A failure is a finding here; the command did what it was asked.
			result.IsError = false
			result.Execution = nil
			return result, nil
		},
	}
}
