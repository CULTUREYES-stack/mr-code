package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

// fileRefRe matches @path or @path#start or @path#start-end references. The
// @ begins a word, so an email, ssh root@host or a link stays as written.
var fileRefRe = regexp.MustCompile(`(^|[\s("'\[])@([^\s#]+)(?:#(\d+)(?:-(\d+))?)?`)

// imageRefRe matches "@image path" and "@shot.png", whatever punctuation
// follows. A name with spaces goes in quotes.
var imageRefRe = regexp.MustCompile(`@(?:image\s+)?(?:'([^'\n]+\.(?i:png|jpe?g|gif|webp))'|"([^"\n]+\.(?i:png|jpe?g|gif|webp))"|([^\s@]+\.(?i:png|jpe?g|gif|webp))\b)`)

// contextTokensMost is the owner's own size for a conversation (the
// context_tokens setting): less than a model holds, or the size of one whose
// provider names none. Zero leaves it to the provider, and a model with no
// size named says itself when it is full.
var contextTokensMost = 0

// contextBytes is how much of the conversation one request to a model can
// carry: its real limit, less room for its answer, at three bytes a token
// until its provider's count says better. Every role and path asks here.
func (m *model) contextBytes(model string) int {
	limit := m.contextLimits[model]
	room := roomFor(limit, m.answerLimits[model])
	if learned := agent.LearnedRoom(model); limit <= 0 && learned > 0 && (room <= 0 || learned < room) {
		return learned
	}
	return room
}

// roomFor is how much conversation goes to a model, in bytes: what it holds,
// less a quarter for the reply, or its longest one when that is shorter, up to
// 32,000 tokens. 0 leaves it to the model.
func roomFor(limit, longest int) int {
	if limit <= 0 || contextTokensMost > 0 && contextTokensMost < limit {
		limit = contextTokensMost
	}
	if limit <= 0 {
		return 0
	}
	reply := min(limit/4, 32000)
	if longest > 0 {
		reply = min(reply, longest)
	}
	return max(8<<10, (limit-reply)*3)
}

func (m *model) runTurn(text string, action ...string) tea.Cmd {
	ctx, cancel := context.WithCancel(tools.FromConversation(context.Background(), m.sessionPath))
	m.cancelTurn = func() { m.stopLanes(); cancel() }
	m.turnStarted = time.Now()
	act := ""
	if len(action) > 0 {
		act = action[0]
	}
	logEvent("turn", fmt.Sprintf("start model=%s action=%s", m.modelName, act), nil)
	m.loadBackups()
	if said := settingsChanged(); said != "" {
		m.addBlock("notice", "Settings", said)
	}
	m.steer, m.waiting, m.phoneWaiting = make(chan string, 16), nil, nil
	// What ended in the background meanwhile is read at the first step, also
	// what this chat started and ended while another chat was open.
	m.shellNotes = append(m.shellNotes, m.chatNotes[m.sessionPath]...)
	// A review does not get the servers' tools, so it is not told of them; a
	// discussion is told what there is, to say it when asked.
	if !m.reviewing {
		if note := m.serversNote(act == "discuss", !m.headless); note != "" {
			m.shellNotes = append(m.shellNotes, note)
		}
	}
	if drift := m.recordDrift(); drift != "" {
		m.addBlock("notice", "MRCODE.md", drift)
	}
	delete(m.chatNotes, m.sessionPath)
	// What does not fit waits for the next turn.
	fit := min(len(m.shellNotes), cap(m.steer))
	for _, note := range m.shellNotes[:fit] {
		m.steer <- note
	}
	m.shellNotes = slices.Clone(m.shellNotes[fit:])
	history, steer, review := m.messages, m.steer, m.reviewing
	activeSkills := m.activeSkills
	// The model says what a request is: a discussion, research or work. No keyword
	// decides. Only a work turn changes files, and every way into it is startWork.
	draft, build := act == "plan", act == "work"
	discuss := act == "discuss"
	changeable := build && !review
	guided := m.guided
	var toolset []agent.Tool
	if changeable {
		// During work the plan can be revised the one way it is made: the
		// model proposes, the owner approves in the plan card.
		toolset = m.workToolset()
	}
	m.resetReading()
	return func() tea.Msg {
		defer cancel()
		// Expand @file#lines references so the model can see the referenced
		// content. Only files inside the project are readable.
		text = m.expandFileRefs(text)
		if m.project != nil {
			// A key in an @file the owner added reaches the model by name.
			text = m.project.Hide(text)
			if !m.launch {
				m.project.ReadAhead()
			}
		}
		work := *m.agent
		work.Images = m.imagesIn(text)
		work.SessionID = m.conversationID
		if act == "helper" && len(action) > 1 {
			work.Model = action[1]
		}
		work.Steer = steer
		work.OnSteer = func(text string) {
			if strings.HasPrefix(text, agent.NotePrefix) {
				return
			}
			m.streamQueue <- streamMsg{kind: "read"}
		}
		work.OnUsage = func(usage provider.Usage) { m.streamQueue <- usage }
		work.SpendOK, work.SpendTurn = m.spendOK, m.spend.turn
		m.spend.follow(m.sessionPath, "")
		// The project's open plan is the truth; a work turn links this
		// conversation to it, also when another conversation approved it.
		attach := build && m.sessionPlan != m.readSpec().ID
		work.Checkpoint = func(msgs []provider.Message) error {
			if err := m.saveSession(msgs); err != nil {
				return err
			}
			if attach && work.PlanID != "" {
				attach = false
				was, _ := os.ReadFile(m.sessionPath + ".plan")
				m.dropDraft(string(was))
				return writeState(m.sessionPath+".plan", []byte(work.PlanID), false)
			}
			return nil
		}
		if discuss || review {
			// These only read: a connected tool may change something.
			work.Tools, work.Connected = m.reviewTools, nil
		}
		if review {
			if m.reviewModel != "" {
				work.Model = m.reviewModel
			}
			diff, err := m.projectDiff(ctx)
			if err != nil {
				m.streamQueue <- turnDoneMsg{err: err}
				return nil
			}
			text += "\n\nProject diff (including unignored new files):\n" + m.project.Hide(diff)
		} else if len(toolset) > 0 {
			registry, err := agent.NewToolRegistry(toolset...)
			if err != nil {
				m.streamQueue <- turnDoneMsg{err: err}
				return nil
			}
			work.Tools = registry
		}
		m.sayNoTools(work.Model)
		did := &stepsTaken{}
		work.OnToolResult = did.follow(work.OnToolResult)
		var turn agent.Turn
		instructions, j, err := m.turnInstructions(ctx, activeSkills, build || review)
		// Every turn that is not work reads and talks: it can propose a plan
		// (or a revised one), and with an open plan it can start the work.
		canPropose := !build && !discuss && !review
		openPlan := j != nil && len(j.Tasks) > 0
		draftWaiting := m.draftWaits()
		proposed, began := 0, ""
		if canPropose {
			offered := append(m.proposeBeginTools(m.ownerHeard, func(kind string) { began = kind }), m.proposePlanTool(func(tasks int) { proposed = tasks }), m.generalRuleTool(), m.keepNoteTool())
			if m.reviewTools != nil {
				for _, one := range m.reviewTools.Specs() {
					tool := m.reviewTools.Lookup(one.Name)
					if one.Name == "shell_output" && (draft || guided || m.launch) {
						tool = talkShellOutput(tool)
					}
					offered = append(offered, tool)
				}
			}
			// Work starts on the owner's ask, never in a step Mr. Code goes on
			// with by himself after their yes to a study or a design.
			if m.workTool != nil && !strings.HasPrefix(text, agent.NotePrefix) {
				offered = append(offered, m.workTool)
			}
			offered = append(offered, m.setAsideTool(func(agreed agreedAside) { m.asideAfterTurn = agreed }))
			offer := func(names ...string) {
				for _, name := range names {
					if m.agent.Tools == nil {
						return
					}
					if tool := m.agent.Tools.Lookup(name); tool != nil {
						offered = append(offered, tool)
					}
				}
			}
			// Seeing is part of every talk: a website, the app, the screen.
			offer("browser", "computer")
			if draft || guided || m.launch {
				if look := m.onlyLooks(); look != nil {
					offered = append(offered, look)
				}
			} else {
				// A direct order (move this, delete that, fix this line) is
				// done here; every step still asks by the owner's permissions.
				offer("write_file", "edit_file", "run_command", "git", "look_at_app")
				if openPlan {
					m.askForPlanned(&work, j.Spec)
				}
				m.tellUsers(&work)
				release := m.holdWhileChanging(&work)
				defer release()
			}
			registry, err := agent.NewToolRegistry(offered...)
			if err != nil {
				m.streamQueue <- turnDoneMsg{err: err}
				return nil
			}
			work.Tools = registry
		}
		// The main conversation can open the folder the owner names, from the
		// home folder as from inside a project.
		if m.openTool != nil && !review && work.Tools != nil && work.Tools.Lookup("open_project") == nil {
			work.Tools = withTool(m.openTool, work.Tools)
		}
		// Servers and plugins are set up from the main conversation only.
		if m.serversTool != nil && !review && !discuss && !m.headless && work.Tools != nil && work.Tools.Lookup("mcp_servers") == nil {
			work.Tools = withTool(m.serversTool, work.Tools)
		}
		if draft && work.Tools != nil && work.Tools.Lookup("propose_plan") != nil {
			// A plan has one way to its card, where it is checked: written as
			// plain words it goes back once. Any other reply is talk.
			told := false
			work.CheckResponse = func(reply string) error {
				if told || proposed > 0 || began != "" || m.beginStage() != "" {
					return nil
				}
				if _, tasks, fault := m.proposedBlueprint(reply, false); fault != nil || tasks == 0 {
					return nil
				}
				told = true
				return errors.New("The owner has no card for this plan yet: a plan is sent with propose_plan, which checks it.")
			}
		}
		var taskStatus, step string
		var board taskBoard
		work.Instructions = instructions
		if err == nil && build && j == nil {
			err = errors.New("no plan is approved yet; say what you want")
		}
		if err == nil && build {
			var guard io.Closer
			history, guard, err = m.prepareProjectFlow(&work, j, history)
			if guard != nil {
				defer guard.Close()
			}
		}
		if err == nil {
			// How a plan is written stays in the instructions through talk
			// and work; where things stand is the card before the message.
			if canPropose || build {
				work.Instructions += m.planShape()
			} else {
				// A review reads alone: nobody else is asked there.
				others := m.asksOthers()
				if review {
					others = nil
				}
				work.Instructions = m.asRole(work.Instructions, "- You are Mr. Code, talking with the owner."+ownGuide, work.Tools, others...)
			}
			if !review {
				work.Here = m.setNow()
			}
			switch {
			case discuss:
				work.Here += "\n- Talk only: read and answer. Nothing changes here."
			case canPropose:
				if m.launch {
					work.Here += readingRule // launchNote says the rest
				} else if draft {
					work.Here += readingRule + "\n- What only the owner can decide, ask, and end there." +
						"\n- Their answers are theirs: none is written down before they give it."
				} else {
					work.Here += talkWords + ways(work.Tools != nil && work.Tools.Lookup("edit_file") != nil)
				}
				if guided {
					work.Here += "\n- Guided mode: talk, read and look. No file of the project changes here; /mode developer opens small orders."
				}
				if draftWaiting {
					yes := "A yes, start or go on from the owner"
					if openPlan && !m.ownWaits() {
						yes = "A yes from the owner to what waits"
					}
					work.Here += "\n- " + yes + ": start_work, first and alone. It opens the card." +
						"\n- A change from them: send only what differs, as changes." + m.waitingShape()
				}
				if openPlan {
					// The conversation answers from the current proof, not
					// from what the plan text or old notes say.
					if board, err := m.evaluateSpec(ctx, j.Spec); err == nil {
						work.Here += "\n\nThe open plan: " + board.Count() + ". " + m.progressWords(j.Spec, board, false) + "\n" + board.Review
					} else {
						work.Here += "\n\nThe open plan's proof could not be read: " + err.Error()
					}
					work.Here += m.openPlanWay()
				} else if !draftWaiting {
					work.Here += m.lastWorkWords() + m.beginRule()
				}
			}
			if !review && !strings.Contains(work.Here, "\n\nProject facts\n") {
				work.Here += m.projectLine()
			}
			if review && j != nil && len(j.Tasks) > 0 {
				work.Progress = func(ctx context.Context, _ []provider.Message) (string, bool, error) {
					board, err := m.evaluateSpec(ctx, j.Spec)
					return "\n\nRecorded proof:\n" + board.Summary() + "\n" + board.brief(), board.Pending, err
				}
			}
			work.ContextBytes = m.contextBytes(work.Model)

			if review {
				turn, err = work.RunTurn(ctx, history, text)
			} else {
				turn, err = m.runOrchestra(ctx, &work, history, text, func(event agent.JudgeEvent) {
					m.streamQueue <- judgeEventMsg{event}
				})
			}
			if err == nil && canPropose && proposed > 0 {
				taskStatus = fmt.Sprintf("Plan drafted · %s. "+waitsForYes, tasksWord(proposed))
			}
			if err == nil && canPropose && began != "" {
				taskStatus = beginParts[began].title + " ready. " + waitsForYes
			}
			if work.Drive {
				taskStatus, step = m.finishPlan(ctx, j, &turn, &err)
				board = j.board
			}
		}
		if err != nil && !errors.Is(err, errRevisedPlan) {
			// The next reply starts from what was really done; waiting for
			// the owner's yes is not a stop.
			if note := did.note(); note != "" && len(turn.Messages) > 0 {
				turn.Messages = append(turn.Messages, provider.Message{Role: "user", Note: true, Content: agent.NotePrefix + note})
				if saveErr := m.saveSession(turn.Messages); saveErr != nil {
					logEvent("session", "stop note not saved", saveErr)
				}
			}
		}
		if !openPlan && !review {
			m.keepLastWork(text, did, err)
		}
		if draft && taskStatus != "" {
			logEvent("plan", taskStatus, nil)
		}
		if err != nil {
			logEvent("turn", "error", err)
		} else {
			logEvent("turn", fmt.Sprintf("done tools=%d status=%s", turn.ToolCalls, taskStatus), nil)
		}
		m.streamQueue <- turnDoneMsg{turn: turn, err: err, taskStatus: taskStatus, jobStep: step, board: board}
		return nil
	}
}

// refreshLimits asks the provider again for its models' limits when it has
// not answered yet, so a provider that comes back declares them for the next
// request. It is quiet: a provider still away says nothing new.
func (m *model) refreshLimits() tea.Cmd {
	if len(m.modelCatalog) > 0 || m.client == nil || m.checking {
		return nil
	}
	// Not a check the owner waits on: sending stays open meanwhile.
	client := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		models, err := client.Models(ctx)
		return connectionMsg{client: client, models: models, err: err, quiet: true}
	}
}

// talkShellOutput reads a command running in the background; it types nothing
// into it: no command runs while an idea is talked through or planned.
func talkShellOutput(tool agent.Tool) agent.Tool {
	return agent.ToolFunc{ToolSpec: tool.Spec(), Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		var a struct{ Input *string }
		if json.Unmarshal(raw, &a) == nil && a.Input != nil && *a.Input != "" {
			return agent.ToolResult{Content: "No command runs while an idea is talked through or planned, so nothing was typed into the shell.", IsError: true}, nil
		}
		return tool.Call(ctx, raw)
	}}
}

// onlyLooks is look_at_app where no command runs: it sees an app that is up.
func (m *model) onlyLooks() agent.Tool {
	if m.agent.Tools == nil {
		return nil
	}
	look := m.agent.Tools.Lookup("look_at_app")
	if look == nil {
		return nil
	}
	return agent.ToolFunc{ToolSpec: look.Spec(), Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		if startsApp(provider.ToolCall{Name: "look_at_app", Arguments: raw}) {
			return agent.ToolResult{Content: "No command runs while an idea is talked through or planned, so the app was not started. Look at it without start when it is already running, or at a page file of the project.", IsError: true}, nil
		}
		return look.Call(ctx, raw)
	}}
}

// allFaults says everything that is missing at once, so one new version can
// mend it all.
func allFaults(faults ...string) string {
	faults = slices.Compact(slices.DeleteFunc(faults, func(fault string) bool { return fault == "" }))
	if len(faults) < 2 {
		return strings.Join(faults, "")
	}
	return "\n- " + strings.Join(faults, "\n- ")
}

// proposedBlueprint reads a plan out of a reply. With an error it still
// returns what it read, so the caller can look for what else is missing.
func (m *model) proposedBlueprint(reply string, required bool) (string, int, error) {
	body, _ := spec.Draft(reply)
	body = m.fromDesign(body)
	plan := spec.Parse(body)
	if !required && len(plan.Tasks) == 0 {
		return "", 0, nil
	}
	var faults []string
	stops := false
	found := func(err error) {
		if err != nil {
			faults = append(faults, err.Error())
			stops = stops || !onlyNoted(err)
		}
	}
	if err := spec.Complete(body); err != nil && spec.Lacks(body) == nil {
		found(noted{err})
	} else {
		found(err)
	}
	if !m.launch && m.root != "" && m.projectTrusted {
		found(checkRuleQuotes(m.root, body))
	}
	found(plan.Validate())
	for _, task := range plan.Tasks {
		// Say exactly what is missing, so the next draft fixes that.
		var missing []string
		if task.Scope == "" {
			found(noted{fmt.Errorf("task %s has no 'scope:' line", task.ID)})
		}
		if len(task.Touches) == 0 {
			missing = append(missing, "a 'touches:' line naming the files it may change")
		}
		if task.Check == "" {
			missing = append(missing, "a 'check:' (one command on the line, or a script in a ``` block right under it)")
		}
		if len(missing) > 0 {
			found(fmt.Errorf("task %s is missing %s", task.ID, strings.Join(missing, ", ")))
		}
		found(m.taskFault(plan, task))
	}
	found(m.shipsFault(body, plan))
	if wrong := m.tickedWrongly(m.readSpec(), plan); len(wrong) > 0 {
		var why []string
		for _, task := range plan.Tasks {
			if reason, found := wrong[task.ID]; found {
				why = append(why, fmt.Sprintf("task %s is ticked, but %s", task.ID, reason))
			}
		}
		found(fmt.Errorf("%s. A finished task keeps its number, scope, files and check word for word with `- [x]`; one that changed is written with `- [ ]` and is built again", strings.Join(why, "; ")))
	}
	if len(faults) == 0 {
		return body, len(plan.Tasks), nil
	}
	fault := errors.New(allFaults(faults...))
	if !stops {
		fault = noted{fault}
	}
	return body, len(plan.Tasks), fault
}

// noted is a fault Main is told of and decides on: it stops nothing.
type noted struct{ error }

// onlyNoted reports a fault that stops nothing, and none.
func onlyNoted(err error) bool {
	var note noted
	return err == nil || errors.As(err, &note)
}

// notesFor tells Main once what it may want to correct in a piece; what it
// leaves after that was its decision.
func (m *model) notesFor(kind string, notes ...string) string {
	path := m.beginPath("noted." + kind)
	data, _ := os.ReadFile(path)
	told := strings.Split(string(data), "\x00")
	var fresh []string
	for _, note := range notes {
		if note = strings.TrimPrefix(strings.TrimSpace(note), "- "); note != "" && !slices.Contains(told, note) {
			fresh = append(fresh, note)
		}
	}
	if len(fresh) == 0 {
		return ""
	}
	if err := writeState(path, []byte(strings.Join(append(told, fresh...), "\x00")), false); err != nil {
		logEvent("notes", "what was told could not be kept", err)
	}
	return "\n\nNotes on the " + kind + ". Nothing waits for them: you decide.\n- One is a mistake: correct only that line, propose_" + kind + " with changes.\n- It is right as it stands: leave it.\n\n- " + strings.Join(fresh, "\n- ")
}

// resetReading clears what the model said it understood, so a new turn starts
// with no stale reading in the header.
func (m *model) resetReading() {
	m.reading, m.readingBuffer = "", ""
	m.readingCaptured = false
}

// expandFileRefs replaces @path and @path#start-end references in the owner's
// message with the referenced file content, so the model can read the actual
// lines. Only files inside the project are readable; anything else is left as-is.
func (m *model) expandFileRefs(text string) string {
	return fileRefRe.ReplaceAllStringFunc(text, func(match string) string {
		groups := fileRefRe.FindStringSubmatch(match)
		// Punctuation after the name belongs to the sentence.
		before, path := groups[1], strings.TrimRight(groups[2], `.,;:!?)]}"'`)
		after := groups[2][len(path):]
		if m.project == nil || m.launch {
			return match
		}
		// The same reader as read_file: inside the project only, secrets
		// refused, links and size checked.
		offset, limit := 0, 0
		if groups[3] != "" {
			offset, _ = strconv.Atoi(groups[3])
			limit = 1
			if groups[4] != "" {
				end, _ := strconv.Atoi(groups[4])
				limit = max(1, end-offset+1)
			}
		}
		body, err := m.project.ReadMention(agent.ForModel(context.Background(), m.contextBytes(m.modelName)), path, offset, limit)
		if _, missing := os.Lstat(filepath.Join(m.root, path)); errors.Is(missing, os.ErrNotExist) {
			if strings.Contains(body, "Close matches") {
				return match + " (" + body + ")"
			}
			return match // "@types/node" or a person's name, not a file here.
		}
		if err != nil {
			return match + " (" + err.Error() + ")"
		}
		return before + fmt.Sprintf("\n[File: %s]\n%s\n[/File]\n", path, body) + after
	})
}

// readingRule asks for the model's reading of a request in one line, which
// the screen pins in the header.
const readingRule = "\n- A change is asked for: open with one line, Understanding: what they want, and which way.\n- Two meanings that lead to different work, or two of their wishes that cannot both hold: ask which one. It is never settled inside the plan."

// talkWords is what a message in conversation can be.
const talkWords = readingRule +
	"\n- A new product gets a folder of its own: open_project, before its plan."

// ways is the one place that says how a message is handled: the same path,
// as long as the work needs. edits is whether this talk can change files.
func ways(edits bool) string {
	order, fault := "", "choose_plan, fix."
	if edits {
		order = "\n- An order, the change itself named: do it, then say what changed. edit_file changes only that passage."
		fault = "one place in one file is fixed now and shown to be gone; more than that: choose_plan, fix."
	}
	return "\n\nStudy first, for whatever is asked" +
		"\n- Talk, search, try, as long as it takes: what they mean, what is there, what is needed." +
		"\n- Discuss it with the owner, and with the advisors where there are any." +
		"\n- It ends with what you recommend, not a plan." +
		"\n\nThen, apart from it, decide with the owner" +
		"\n- Choose again when what you find changes it. The owner's choice wins." +
		"\n- A question: answer it." + order +
		"\n- A fault: see it happen, find its cause. Then " + fault +
		"\n- An experiment: try_in_copy, and say what it showed. Nothing is kept until the owner says." +
		"\n- New, not known enough, or cannot be undone: the study goes to them (propose_study). Then choose_plan: full, fix or open." + toLive
}

// toLive is how finished work reaches people: after a plan, a fix or a small
// change. The owner says yes to each step but the preview.
const toLive = "\n\nWhen work is finished, the way to live" +
	"\n- It has a page to see: open it for them without asking (look_at_app with show)." +
	"\n- Then suggest the next step this project still needs, one at a time: commit, push, deploy or store, live check. For something only they run, it ends at the preview." +
	"\n- Going live the first time: ask what is not known and matters here, such as where it lives, its data and backup, keys, domain, cost a month." +
	"\n- Their yes: do that step. Not now: leave it, and bring it up when they come back to this work." +
	"\n- After each step, and at a not now: keep_note with way_to_live." +
	"\n- Live: open the real address as a user, then say how to update it and how to go back."

// openPlanWords is what can happen with a plan that is open.
const openPlanWords = "\n- The owner asks for its work: start_work with open_plan." +
	"\n- Something new: study it, then choose_plan. A full plan and a fix go into this one, open leaves it." +
	"\n- The owner adds to it: propose_plan with changes, only the lines that differ or are new. On their yes it replaces this one, which is kept with its proof." + changedIdea

// openPlanWay is openPlanWords, or what comes first when the design it was made
// for changed.
func (m *model) openPlanWay() string {
	if m.ownWaits() {
		return "\n- Its work goes on after their yes or no to what waits."
	}
	if m.planOutdated() {
		return "\n- " + followDesign
	}
	if m.correcting() {
		if due, err := m.causeDue(m.readSpec(), nil, time.Now()); err == nil && due != "" {
			return "\n- " + due + "\n- /plan cancel leaves the open plan as it is."
		}
	}
	const itsWork = "\n- The owner asks for the open plan's work: start_work with open_plan. What is new stays for after it."
	switch m.newWay() {
	case fullPlanKind, fixPlanKind:
		return m.intoPlan() + itsWork
	case openPlanKind:
		return m.beginRule() + " For something else: judge_change and its own study first." + itsWork
	case studiedWay:
		return m.beginRule() + itsWork
	}
	return openPlanWords
}

// waitsForYes ends the status of a turn that left something for the owner.
const waitsForYes = "Review and approve to go on."

// planFormat is how every plan is written, wherever it is drafted.
const planFormat = "\n\nThe shape of a plan\n" +
	"# Short name of the plan\n" +
	"## Requirements\n" +
	"- **R1** what must be true\n" +
	"  - **C1** WHEN <situation> THEN <what the person sees and gets, and what the program does> because: <the fact it rests on> proof: <task number>\n" +
	"## Design\n" +
	"- Each decision: what, why, where in the code\n" +
	"- What stays as it is\n" +
	"- Ships: the folders people are handed, made by `the command that only builds them`, used by `what who gets them runs`\n" +
	"- Never ships: the secret files, separated by commas, or —\n" +
	"### Project rules for this plan\n" +
	"- \"the rule's exact words\" — FILE:LINE · why it applies, or what is wrong with it\n" +
	"- N lines of these files are not used in this plan.\n" +
	"### Not in this plan\n" +
	"- What the owner did not ask for, or agreed to leave out, and why\n" +
	"## Tasks\n" +
	"- [ ] **1** short name\n" +
	"      serves: R1\n" +
	"      needs: — (or task numbers, separated by commas)\n" +
	"      takes: what it uses from those tasks, and the shape both keep to\n" +
	"      touches: files, separated by commas\n" +
	"      scope: what to get right, and the skill or server that fits\n" +
	"      check: one command (or a script in a ``` block right under this line)\n" +
	"      as a user: the path from the design it walks (last task only, when a design was approved)\n" +
	"\nAbout the shape\n" +
	"- Whole and in detail: it is the owner's main document. Paths are the project's own.\n" +
	"- Tasks come from what was found and what is needed: every place that must change, nothing else.\n" +
	"- Checks prove the goal the study recommends, by what the work does, not by how it is written: the need is met, and what uses the place keeps what it gets. The project's own tests where they show it.\n" +
	"- The requirements cover all the owner asked, and what each person meets: screens, words, states.\n" +
	"- Requirements weigh three: what the owner means, what was found, what can be done. Where they disagree, ask the owner.\n" +
	"- The owner's clear rules hold. Only the owner gives an exception.\n" +
	"- Ships and Never ships: only when something is built to hand over. The building command needs no real key and publishes nothing. Never ships names every file the owner's words or the project itself call private.\n" +
	"- A check fails before its task's work and passes after it. Every step in it must succeed; write an expected failure as `! command`.\n" +
	"- A task's check runs what proves that task. The project's whole test set runs once, in the last task.\n" +
	"- A check starts in the project's root, names no protected file (.env, keys) and leaves the files as they were.\n" +
	"- What a person meets is checked by what they meet, not only by the logic.\n" +
	"- The last task runs the finished product as a person would, and serves every requirement. It also removes what the work made for itself.\n" +
	"- A revised plan keeps every condition. One the owner agreed to drop stands under Not in this plan. A finished task keeps its words and its [x]; the last task walks what changed and what that touches."

// wrongPlan is how a work turn changes the plan it works on.
const wrongPlan = "- The code is wrong: repair the code. The plan stays as it is.\n" +
	"- The plan is wrong, or the owner adds something: propose_plan with changes, only the lines that differ and those they touch, and why. Then begin your reply with NEEDS_OWNER: and what changed.\n"

// workToolset is every tool a work turn gets of its own, propose_plan among
// them: the one way to revise the plan.
func (m *model) workToolset() []agent.Tool {
	tools := []agent.Tool{m.skillTool(), m.proposePlanTool(func(int) {}), m.keepNoteTool(), m.nameCauseTool(), m.tryToBreakTool(), m.generalRuleTool()}
	if m.beginText("design.md") != "" || m.beginText("design.kept.md") != "" {
		// A decision the work shows wrong goes back to the design.
		tools = append(tools, m.proposeBeginTools(nil, func(string) {})[1])
	}
	if m.project != nil {
		tools = append(tools, m.withoutDenied(m.project.Tools())...)
		tools = append(tools, conversationSearchTool(func() []provider.Message { return m.messages }, m.stateDir, func() string { return m.sessionPath }, m.askOwner), importedChatTool(m.stateDir))
	}
	return tools
}

// liveTestFault holds a plan for something designed with the owner to its
// live test: the last task walks the finished product as a person does and
// serves every requirement. A plan without an approved design (a fix, a
// straight plan) is not held to it.
func (m *model) liveTestFault(body string, plan spec.Spec) error {
	// A design approved before it had a live test is not held to one.
	if !strings.Contains(strings.ToLower(m.beginText("design.md")), "## live test as a user") || len(plan.Tasks) == 0 {
		return nil
	}
	last := plan.Tasks[len(plan.Tasks)-1]
	for _, task := range plan.Tasks[:len(plan.Tasks)-1] {
		if task.AsUser != "" {
			return fmt.Errorf("task %s has an 'as a user:' line, but the live test is the last task only; move it there", task.ID)
		}
	}
	if last.AsUser == "" {
		return fmt.Errorf("the last task must be the design's live test as a user: an 'as a user:' line with its path, serving every requirement, and a check that runs the finished product")
	}
	var missing []string
	for _, r := range spec.ReadBlueprint(body).Requirements {
		if !slices.Contains(last.Serves, r.ID) {
			missing = append(missing, r.ID)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("the live test, task %s, must serve every requirement; add %s to its 'serves:' line", last.ID, strings.Join(missing, ", "))
	}
	return nil
}

// withTool is the tools with one more in front.
func withTool(tool agent.Tool, have *agent.ToolRegistry) *agent.ToolRegistry {
	all := []agent.Tool{tool}
	for _, one := range have.Specs() {
		all = append(all, have.Lookup(one.Name))
	}
	if registry, err := agent.NewToolRegistry(all...); err == nil {
		return registry
	}
	return have
}
