package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// Every study takes the same seven steps. What it must find out follows from
// the kind of project and the facts of the change, never from the model's
// choice.

const (
	lookedInto = "How it was looked into"
	stillOpen  = "Still open for you"
)

// saysNone reads a part that begins with None.
func saysNone(body string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimLeft(body, "-*_ \n")), "none")
}

// studyShape is the seven steps, in the words the owner reads, with a line for
// each thing the study of this change must find out.
func (m *model) studyShape() string {
	judged, _ := m.judgedChange()
	found := ""
	for _, need := range studyNeeds(judged, m.projectKind()) {
		found += "- **" + need.name + ":** " + need.ask
		if need.sourced && !need.seen {
			found += "; the `command`, `file` or address it came from, or None and why"
		}
		found += "\n"
	}
	if found == "" {
		found = "- **Name:** a line for each thing judge_change says it must find out, with its source, or None and why.\n"
	}
	if len(m.judgeModels) > 0 {
		found += "- **" + advisorsSaid + ":** once they read it, each point: taken, checked, or left and why\n"
	}
	return "# Short name\n" +
		"## What you want\nIn the owner's terms: what must be true when it is done, and what must not change.\n" +
		"## What it is made of\nIts parts, and who or what meets each.\n" +
		"## What matters most\nThe wrong assumption that would cost most, first.\n" +
		"## " + lookedInto + "\n- What you ran, opened or read for it: the `command`, `file` or address.\n" +
		"## What was found\n" + found +
		"## What follows\nWhat was found, in short. What you recommend and why, and what will show that it worked; what the advisors recommend, where it differs; what would change it. Recommendations only, not a plan.\n" +
		"## " + stillOpen + "\nNone, or what they left for later."
}

// advisorsSaid names where the study holds the advisors' words.
const advisorsSaid = "What the advisors said"

// discussed names where it holds what the talk with the owner came to.
const discussed = "What was discussed"

// studyNeed is one thing a study must find out. A sourced one names the
// command, file or address it came from.
type studyNeed struct {
	name, ask string
	sourced   bool
	// seen is a finding that must be seen happening: it names a command that ran.
	seen bool
}

// kindNeeds are what each kind of project must find out before something new,
// unknown or lasting is designed in it.
var kindNeeds = map[string][]studyNeed{
	"app": {
		{"The people and their pains", "each kind of person who will use it, and what hurts them today", false, false},
		{"Similar products", "what they do well and what their users miss", true, false},
	},
	"service": {
		{"Who calls it", "each caller, and what it relies on", true, false},
		{"When a part fails", "what each caller gets then", false, false},
	},
	"data": {
		{"The data itself", "a real sample: its shape, gaps and size", true, false},
		{"Who reads the result", "and what they rely on in it", false, false},
	},
	"calculation": {
		{"Results known to be right", "to compare with, and where they come from", true, false},
		{"How exact it must be", "and for which inputs", false, false},
	},
	"ML": {
		{"Measured today", "the number now, with the model, data and machine it was measured on", true, false},
		{"What may vary", "between two runs, and what must stay the same", false, false},
	},
	"library": {
		{"What it promises its callers", "the names and behavior they build on", true, false},
		{"Versions it must work with", "of the language and of what it stands on", true, false},
	},
	"mixed": {
		{"The people and their pains", "each kind of person who will use it, and what hurts them today", false, false},
		{"Where the parts meet", "what one hands the other, and what happens when it does not arrive", true, false},
	},
}

// studyNeeds are what the study of this change must find out.
func studyNeeds(judged changeSize, kind string) []studyNeed {
	var needs []studyNeed
	if judged.Changes {
		needs = append(needs, studyNeed{"What it is for", "what the project says of this place in its notes, comments, lists and settings; what it is joined to; what that asks of this change", true, false})
		// What others use, nobody knows or cannot be undone is seen happening first.
		today := studyNeed{"How it is today", "read the place, or see it with try_in_copy", true, false}
		if judged.Consequential() {
			today = studyNeed{"How it is today", "reproduce or measure it, with try_in_copy or a command, and name the `command` you ran; or begin with None and why it cannot be tried", true, true}
		}
		needs = append(needs, today)
	}
	if len(judged.Uses) > 0 {
		needs = append(needs, studyNeed{"Who uses it", "what each must keep getting", true, false})
	}
	if judged.Unknown {
		needs = append(needs, studyNeed{"What was not known", "the answer and how you got it, or what the owner said of it", false, false})
	}
	if judged.Lasting {
		needs = append(needs, studyNeed{"If it goes wrong", "what is lost, and what is kept first", false, false})
	}
	if judged.Makes {
		needs = append(needs,
			studyNeed{"What already exists", "here, in what it connects to, and among your own skills and connected tools (use_skill search), so nothing is built twice", true, false},
			studyNeed{"Versions today", "of what it stands on, looked up now", true, false})
	}
	if judged.Study {
		needs = append(needs, studyNeed{discussed, "with the owner: what they said, what was settled, what was dropped; or None and why", false, false})
		for _, need := range kindNeeds[kind] {
			// A change to what is there is not compared with other products.
			if need.name != "Similar products" || judged.Makes {
				needs = append(needs, need)
			}
		}
	}
	return needs
}

// needsText lists what has to be found out, for the model.
func needsText(needs []studyNeed) string {
	if len(needs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nLook first at what you have for it: use_skill with search. Its study must find out:")
	for _, need := range needs {
		b.WriteString("\n- **" + need.name + ":** " + need.ask)
	}
	return b.String()
}

var studyLine = regexp.MustCompile(`^\s*(?:#{2,}\s+|(?:[-*•]\s+)?\*\*)([^:*#]+?)\s*:?\s*(?:\*\*\s*:?\s*(.*))?$`)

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

// studyFault says what a study still lacks, or nil. What must be seen happening
// names a command that ran.
func studyFault(text string, needs []studyNeed, ran []ranCommand) error {
	names := append([]string{}, beginParts["study"].sections...)
	for _, need := range needs {
		names = append(names, need.name)
	}
	parts := studyParts(text, names)
	// None counts with its reason.
	none := func(body string) bool {
		return saysNone(body) && len(strings.Fields(strings.TrimLeft(body, "-*_ \n"))) > 1
	}
	var missing, unsourced, untried []string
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
		case need.seen && !none(body) && !namesRun(body, ran):
			untried = append(untried, need.name)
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
	if len(untried) > 0 {
		if names := ranNames(ran); names != "" {
			faults = append(faults, "it names no command you ran for: "+strings.Join(untried, "; ")+". Name the one that showed it, in backticks as it ran: "+names+". Or reproduce or measure it now, or begin it with None and why it cannot be tried")
		} else {
			faults = append(faults, "nothing was tried for: "+strings.Join(untried, "; ")+". Reproduce or measure it, with try_in_copy or a command, and name the `command`; or begin it with None and why it cannot be tried")
		}
	}
	if len(faults) == 0 {
		return nil
	}
	err := errors.New(strings.Join(faults, ". And "))
	if len(missing) == 0 {
		return noted{err}
	}
	return err
}

// judgedChange is the last judgement of the work at hand.
func (m *model) judgedChange() (judged changeSize, found bool) {
	err := json.Unmarshal([]byte(m.beginText("judged.json")), &judged)
	return judged, err == nil
}

// ranCommand is a command Main really ran, in a copy or here, and how it ended.
type ranCommand struct {
	Command, Ended string
	InCopy         bool
}

// ranHere is the one record of them, in one conversation. It goes when the
// work closes or is cancelled.
type ranHere struct {
	Chat string
	Ran  []ranCommand
}

var ranLock sync.Mutex

func (m *model) ran() []ranCommand {
	var kept ranHere
	if json.Unmarshal([]byte(m.beginText("ran.json")), &kept) != nil || kept.Chat != m.sessionPath {
		return nil
	}
	return kept.Ran
}

// keepRan records one. The same command ending the same way is kept once.
func (m *model) keepRan(run ranCommand) error {
	ranLock.Lock()
	defer ranLock.Unlock()
	run.Command = strings.TrimSpace(m.project.Hide(run.Command))
	kept := m.ran()
	if slices.Contains(kept, run) {
		return nil
	}
	data, err := json.Marshal(ranHere{m.sessionPath, append(kept, run)})
	if err != nil {
		return err
	}
	return writeState(m.beginPath("ran.json"), data, false)
}

// noteRun records a command of Main's own that ran to an end here.
func (m *model) noteRun(play func(context.Context) (agent.ToolResult, error)) func(context.Context) (agent.ToolResult, error) {
	return func(ctx context.Context) (agent.ToolResult, error) {
		result, err := play(ctx)
		if run := result.Execution; run != nil && run.ExitCode != nil {
			if keepErr := m.keepRan(ranCommand{Command: run.Command, Ended: fmt.Sprintf("exit %d", *run.ExitCode)}); keepErr != nil {
				logEvent("study", "command not recorded", keepErr)
			}
		}
		return result, err
	}
}

var (
	commandParts = regexp.MustCompile(`\n|&&|\|\||;|\|`)
	quotedText   = regexp.MustCompile("`([^`]+)`")
)

// partsOf are the single commands in one command line.
func partsOf(command string) []string {
	var parts []string
	for _, part := range commandParts.Split(command, -1) {
		if part = strings.Join(strings.Fields(part), " "); part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

// namesRun says whether the text names, in backticks, a command that is on the
// record: each of its parts, whole or without its last arguments.
func namesRun(text string, ran []ranCommand) bool {
	for _, quoted := range quotedText.FindAllStringSubmatch(text, -1) {
		named := partsOf(quoted[1])
		for _, run := range ran {
			real := partsOf(run.Command)
			if len(named) > 0 && !slices.ContainsFunc(named, func(part string) bool {
				return !slices.ContainsFunc(real, func(one string) bool {
					return one == part || strings.Contains(part, " ") && strings.HasPrefix(one, part+" ")
				})
			}) {
				return true
			}
		}
	}
	return false
}

// ranNames lists the last recorded commands as the study can name them.
func ranNames(ran []ranCommand) string {
	var names []string
	for _, run := range slices.Backward(ran) {
		for _, part := range partsOf(run.Command) {
			if !strings.Contains(part, "`") && !slices.Contains(names, "`"+part+"`") {
				names = append(names, "`"+part+"`")
				break
			}
		}
		if len(names) == 6 {
			break
		}
	}
	return strings.Join(names, ", ")
}

// sizeText is what is kept of how big the change is, with what was tried in a
// copy.
func (m *model) sizeText(judged changeSize) string {
	text := judged.card()
	for _, run := range m.ran() {
		if run.InCopy {
			text += "\nTried in a copy: `" + strings.Join(strings.Fields(run.Command), " ") + "`, " + run.Ended + "."
		}
	}
	return text
}

// planSize is what was judged for the plan that waits, apart from what is
// judged for anything else meanwhile.
const planSize = "plan.size"

// judgedFor names the chat whose drafted plan these facts are of. With no plan
// open each chat has its own draft, and the facts are kept once.
const judgedFor = "judged.for"

// planFrom is what a waiting plan was made from: the place of its study, then
// what was judged. What is studied or judged after it is not its own.
const planFrom = "plan.from"

const noStudy = "none"

// notePlanFrom keeps it as the plan is sent. The open plan's own correction
// takes nothing from something new.
func (m *model) notePlanFrom() error {
	place := noStudy
	if _, _, _, open := m.openPlan(); !open || !m.working && m.ownStart() {
		place = cmp.Or(m.beginText(studyPlace), noStudy)
	}
	return writeState(m.beginPath(planFrom), []byte(place+"\n"+m.beginText("judged.json")), false)
}

// planMadeFrom reads it. A plan an earlier version left waiting has none: it is of
// what stands now.
func (m *model) planMadeFrom() (place, judged string) {
	if !fileReadable(m.beginPath(planFrom)) {
		return m.beginText(studyPlace), m.beginText("judged.json")
	}
	place, judged, _ = strings.Cut(m.beginText(planFrom), "\n")
	return strings.TrimPrefix(place, noStudy), judged
}

// factsGone is whether what was judged for this chat's first plan is no longer
// there: another chat drafted one since, or dropped it.
func (m *model) factsGone() bool {
	if _, _, _, open := m.openPlan(); open {
		return false
	}
	of := m.beginText(judgedFor)
	return of != "" && of != filepath.Base(m.sessionPath) || of == "" && m.planSizeText() == ""
}

func (m *model) planSizeText() string {
	return cmp.Or(m.beginText(planSize), m.beginText("size"))
}

// ownPlanSize gives a plan an earlier version left waiting its own copy.
func (m *model) ownPlanSize() error {
	size := m.beginText("size")
	if size == "" || m.beginText(planSize) != "" || !fileReadable(m.draftPath()) {
		return nil
	}
	return writeState(m.beginPath(planSize), []byte(size), false)
}

// keepJudged saves it for the study and its card.
func (m *model) keepJudged(judged changeSize) error {
	data, err := json.Marshal(judged)
	if err != nil {
		return err
	}
	return errors.Join(m.ownPlanSize(), writeState(m.beginPath("judged.json"), data, false), writeState(m.beginPath("size"), []byte(m.sizeText(judged)), false))
}

// studyMethod fits how the study is made to what Main has shown and takes.
func (m *model) studyMethod() string {
	main, said := m.capabilityOf("Main", m.modelName), ""
	if main.seen.losesSteps() {
		said += "\nLook into one thing at a time, and keep each line of the study short."
	}
	if len(main.says.Inputs) > 0 && !slices.Contains(main.says.Inputs, "image") && visualKind(m.projectKind()) {
		said += "\nYou take no pictures: read what a screen shows as text, and ask the owner what only a look can tell."
	}
	return said
}

const tryInCopy = "try_in_copy"

// tryInCopyTool lets a study see for itself: a command runs in a copy that is
// thrown away, for no longer than it says, and Mr. Code notes what happened.
func (m *model) tryInCopyTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        tryInCopy,
			Description: "Run a command in a copy that is thrown away: how it is today, a fault, a measure.\n- A fault it shows goes into the findings, and ends in the work or before the owner. Changing the trial does not mend it.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"seconds":{"type":"integer","description":"The longest it may take"},"network":{"type":"boolean"}},"required":["command","seconds"],"additionalProperties":false}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			refuse := func(why string) (agent.ToolResult, error) { return agent.ToolResult{Content: why, IsError: true}, nil }
			var args struct {
				Command string
				Seconds int
				Network bool
			}
			if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Command) == "" || args.Seconds <= 0 {
				return refuse("Send the command and the most seconds it may take.")
			}
			if m.launch || m.project == nil {
				return refuse("No project is open to copy.")
			}
			if m.headless && m.project.SandboxImage == "" && tools.SandboxAvailable() == tools.SandboxNone {
				// Only a sandbox keeps a command in its copy, and nobody is here to see.
				return refuse("Not run: this computer has no sandbox to keep a trial in its copy, and nobody is watching. Read the files instead. The owner can install bubblewrap (Linux) or name a container with --sandbox-image.")
			}
			before, err := m.project.FileSums(ctx)
			if err != nil {
				return agent.ToolResult{}, err
			}
			dir, done, err := m.project.Copy(ctx)
			if err != nil {
				return refuse("Not run: no copy could be made: " + err.Error())
			}
			defer done()
			command := m.project.PlainCommand(args.Command)
			result, runErr := m.project.TryInCopy(ctx, dir, command, args.Network, time.Duration(args.Seconds)*time.Second)
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			run := result.Execution
			if run == nil || run.Status == "not run" || run.Status == "hook blocked" {
				return result, runErr
			}
			ended := "did not run to its end"
			switch {
			case run.Status == "interrupted":
				ended = fmt.Sprintf("stopped after its %d seconds", args.Seconds)
			case run.ExitCode != nil:
				ended = fmt.Sprintf("exit %d", *run.ExitCode)
			}
			result.Content = m.project.Hide(result.Content) + "\nIn a copy, now thrown away: " + ended + "."
			if after, err := m.project.FileSums(ctx); err != nil {
				result.Content += "\nWhether files of the project itself changed is not known: " + err.Error()
			} else if changed := tools.ChangedFiles(before, after); len(changed) > 0 {
				ended += "; files of the project itself changed meanwhile: " + someOf(changed)
				result.Content += "\nFiles of the project itself changed meanwhile: " + strings.Join(changed, ", ") + ". If the command did it, tell the owner and put them back; /undo can."
			}
			if err := m.keepRan(ranCommand{command, ended, true}); err != nil {
				return agent.ToolResult{}, err
			}
			// A failure is a finding here: the command did what it was asked.
			result.IsError, result.Execution = false, nil
			return result, nil
		},
	}
}
