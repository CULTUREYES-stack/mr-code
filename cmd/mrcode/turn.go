package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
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
// follows.
var imageRefRe = regexp.MustCompile(`@(?:image\s+)?([^\s@]+\.(?i:png|jpe?g|gif|webp))\b`)

// contextTokensUnknown is the conversation room for a model whose limit the
// provider does not report (the context_tokens setting). Zero leaves it to the
// model: a request it finds too long is sent again with half, and that room
// is kept for the model.
var contextTokensUnknown = 0

// contextBytes is how much of the conversation one request to a model can
// carry: its real limit, less room for its answer, at about three bytes a
// token. Every role and path asks here.
func (m *model) contextBytes(model string) int {
	return roomFor(m.contextLimits[model])
}

func roomFor(limit int) int {
	if limit <= 0 {
		limit = contextTokensUnknown
	}
	if limit <= 0 {
		return 0
	}
	answer := min(limit/4, 32000)
	return max(8<<10, (limit-answer)*3)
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
	m.steer, m.waiting = make(chan string, 16), nil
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
	for _, note := range m.shellNotes {
		select {
		case m.steer <- note:
		default:
		}
	}
	m.shellNotes = nil
	atomic.StoreInt32(&m.hurry, 0)
	history, steer, review := m.messages, m.steer, m.reviewing
	activeSkills := m.activeSkills
	// A plain request is the normal path. The model reads the whole message and
	// says what it is: a discussion, research, or permission to build. Nothing
	// here greps for a keyword, and no mode decides for the owner. Only a work
	// turn changes files; every way into work (the plan card, /work, the model
	// starting it when the owner asks) comes through startWork.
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
			atomic.StoreInt32(&m.hurry, 0)
			m.streamQueue <- streamMsg{kind: "read"}
		}
		work.OnUsage = func(usage provider.Usage) { m.streamQueue <- usage }
		work.SpendOK = m.spendOK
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
		did := &stepsTaken{}
		work.OnToolResult = did.follow(work.OnToolResult)
		var turn agent.Turn
		instructions, j, err := m.turnInstructions(ctx, activeSkills, build || review)
		// Every turn that is not work reads and talks: it can propose a plan
		// (or a revised one), and with an open plan it can start the work.
		canPropose := !build && !discuss && !review
		openPlan := j != nil && len(j.Tasks) > 0
		waitingCard, draftWaiting := m.waitingDraft()
		proposed, began := 0, ""
		if canPropose {
			tools := append(m.proposeBeginTools(func() int { return ownerSpoke(history, text) + int(atomic.LoadInt32(&m.answers)) }, func(kind string) { began = kind }), m.proposePlanTool(func(tasks int) { proposed = tasks }))
			if m.reviewTools != nil {
				for _, spec := range m.reviewTools.Specs() {
					tools = append(tools, m.reviewTools.Lookup(spec.Name))
				}
			}
			// Work starts on the owner's ask, never in a step Mr. Code goes on
			// with by himself after their yes to a study or a design.
			if m.workTool != nil && !strings.HasPrefix(text, agent.NotePrefix) {
				tools = append(tools, m.workTool)
			}
			offer := func(names ...string) {
				for _, name := range names {
					if m.agent.Tools == nil {
						return
					}
					if tool := m.agent.Tools.Lookup(name); tool != nil {
						tools = append(tools, tool)
					}
				}
			}
			// Seeing is part of every talk: a website, the app, the screen.
			offer("browser", "computer")
			if draft || guided || m.launch {
				if look := m.onlyLooks(); look != nil {
					tools = append(tools, look)
				}
			} else {
				// A direct order (move this, delete that, fix this line) is
				// done here; every step still asks by the owner's permissions.
				offer("write_file", "edit_file", "run_command", "git", "look_at_app")
				if openPlan {
					m.askForPlanned(&work, j.Spec)
				}
				release := m.holdWhileChanging(&work)
				defer release()
			}
			work.Tools, _ = agent.NewToolRegistry(tools...)
		}
		// The main conversation can open the folder the owner names, from the
		// home folder as from inside a project.
		if m.openTool != nil && !review && work.Tools != nil && work.Tools.Lookup("open_project") == nil {
			tools := []agent.Tool{m.openTool}
			for _, spec := range work.Tools.Specs() {
				tools = append(tools, work.Tools.Lookup(spec.Name))
			}
			if registry, regErr := agent.NewToolRegistry(tools...); regErr == nil {
				work.Tools = registry
			}
		}
		// Servers and plugins are set up from the main conversation only.
		if m.serversTool != nil && !review && !discuss && !m.headless && work.Tools != nil && work.Tools.Lookup("mcp_servers") == nil {
			tools := []agent.Tool{m.serversTool}
			for _, spec := range work.Tools.Specs() {
				tools = append(tools, work.Tools.Lookup(spec.Name))
			}
			if registry, regErr := agent.NewToolRegistry(tools...); regErr == nil {
				work.Tools = registry
			}
		}
		var taskStatus, step string
		var board taskBoard
		work.Instructions = instructions
		if err == nil && build && j == nil {
			err = errors.New("no plan is approved yet; describe what you want built, then approve the plan Mr. Code drafts")
		}
		if err == nil && build {
			var guard io.Closer
			history, guard, err = m.prepareProjectFlow(&work, j, history)
			if guard != nil {
				defer guard.Close()
			}
		}
		if err == nil {
			if !build && !review {
				// Every conversation path states its reading first, so the
				// owner can correct it before anything is planned.
				work.Instructions += readingRule
			}
			if discuss {
				work.Instructions += "\n\nDiscussing\n- Discuss the owner's intent and investigate using read-only tools.\n- Explain tradeoffs or ask a focused question if the answer would change what gets built."
			}
			if draft {
				work.Instructions += "\n\nThe owner wants something built\n- When only they can decide what would change it (which folder it is built in, who provides a service, what is left out), ask it in a few short questions and end your reply there: the owner answers, and you go on.\n- Never answer your own question or write it down as if it were settled."
			}
			if build && !review {
				work.Instructions += wrongPlan + m.wrongDesign() + m.planShape()
			}
			if draft || canPropose {
				if canPropose {
					// No command was typed, so the message itself carries the
					// intent. The model reads all of it and decides.
					work.Instructions += "\n\nHow to answer a message" +
						"\n- Read the whole message before choosing a step." +
						"\n- Answer greetings and questions directly; never treat a greeting as a request to work or use tools, and avoid recapping project state unless it is relevant." +
						"\n- For a small fix or selective undo, read the current file and use edit_file on just the requested passage. Preserve unrelated work and avoid whole-file replacement or a broad rollback.\n- A direct order you can carry out now (move, copy, rename, delete or clean up files, correct a line, run or check something, look something up) needs no plan: do it with your tools, then say what changed. Never send the owner to do by hand what a tool of yours does." +
						"\n- Something to build, or a change that needs design, gets a plan first (how it starts is below), and its tasks are built in work on the approved plan, not in conversation." +
						"\n- A new app or product that is not part of the open project gets a folder of its own: open it with open_project (create when it is new) before proposing the plan, since a plan is built in the project that is open." +
						"\n- The plan's text goes only into propose_plan; the owner reads it whole in the plan card, so your reply is two or three sentences on what it does and where it is built."
					if guided {
						work.Instructions += "\n- The owner chose Guided mode: here you talk the idea through, read, look at pages and screens, and change no file; /mode developer lets you carry out small orders."
					}
					if draftWaiting {
						work.Instructions += "\n- " + waitingCard.waits() + " is waiting for the owner's approval, and nothing of it can be built before that." +
							"\n- When the owner asks, in any words, to approve it, start or go on, call start_work as your first and only step, with no advisor or Coder before it: the card opens and the owner approves it there." +
							"\n- When the owner wants changes, send the revised text the way it was sent."
					}
					if openPlan {
						// The conversation answers from the current proof, not
						// from what the plan text or old notes say.
						if board, err := m.evaluateSpec(ctx, j.Spec); err == nil {
							work.Instructions += "\n\nWhere the open plan stands, from its recorded checks: " + board.Count() + ". " + m.progressWords(j.Spec, board, false) + "\n" + board.Review
						}
						work.Instructions += "\n\nThe open plan" +
							"\n- An approved plan is open (above). When the owner asks, in any words, for its work to start or continue, call start_work." +
							"\n- When the owner wants something the plan does not cover, send a revised plan with propose_plan, written in the format below; approving it files the current plan with its proof." + changedIdea
					} else {
						work.Instructions += m.beginRule()
					}
				}
				work.Instructions += m.planShape()
			}
			if review && j != nil && len(j.Tasks) > 0 {
				work.Progress = func(ctx context.Context, _ []provider.Message) (string, bool, error) {
					board, err := m.evaluateSpec(ctx, j.Spec)
					return "\n\nRecorded proof:\n" + board.Summary() + "\n" + board.Details, board.Pending, err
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
			if err == nil && draft && proposed == 0 && began == "" && m.beginStage() == "" {
				body, tasks, validationErr := m.proposedBlueprint(turn.AssistantText, false)
				// A reply that is not a whole plan is talk, and waits for the
				// owner; a plan goes through propose_plan, which checks it.
				if validationErr == nil && tasks > 0 {
					err = writeState(m.sessionPath+".draft.md", []byte(body), false)
					if err == nil {
						taskStatus = fmt.Sprintf("Plan drafted · %s. "+waitsForYes, tasksWord(tasks))
					}
				}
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

func (m *model) proposedBlueprint(reply string, required bool) (string, int, error) {
	body, _ := spec.Draft(reply)
	body = m.fromDesign(body)
	plan := spec.Parse(body)
	if !required && len(plan.Tasks) == 0 {
		return "", 0, nil
	}
	if err := spec.Complete(body); err != nil {
		return "", 0, err
	}
	if !m.launch && m.root != "" && m.projectTrusted {
		if err := checkRuleQuotes(m.root, body); err != nil {
			return "", 0, err
		}
	}
	if err := plan.Validate(); err != nil {
		return "", 0, err
	}
	for _, task := range plan.Tasks {
		// Say exactly what is missing, so the next draft fixes that.
		var missing []string
		if task.Scope == "" {
			missing = append(missing, "a 'scope:' line")
		}
		if len(task.Touches) == 0 {
			missing = append(missing, "a 'touches:' line naming the files it may change")
		}
		if task.Check == "" {
			missing = append(missing, "a 'check:' (one command on the line, or a script in a ``` block right under it)")
		}
		if len(missing) > 0 {
			return "", 0, fmt.Errorf("task %s is missing %s", task.ID, strings.Join(missing, ", "))
		}
	}
	if err := m.planFault(plan); err != nil {
		return "", 0, err
	}
	if err := m.shipsFault(body, plan); err != nil {
		return "", 0, err
	}
	if wrong := m.tickedWrongly(m.readSpec(), plan); len(wrong) > 0 {
		var why []string
		for _, task := range plan.Tasks {
			if reason, found := wrong[task.ID]; found {
				why = append(why, fmt.Sprintf("task %s is ticked, but %s", task.ID, reason))
			}
		}
		return "", 0, fmt.Errorf("%s. A finished task keeps its number, scope, files and check word for word with `- [x]`; one that changed is written with `- [ ]` and is built again", strings.Join(why, "; "))
	}
	return body, len(plan.Tasks), nil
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
		body, err := m.project.ReadMention(context.Background(), path, offset, limit)
		if err != nil {
			return match + " (" + err.Error() + ")"
		}
		return before + fmt.Sprintf("\n[File: %s]\n%s\n[/File]\n", path, body) + after
	})
}

// planFormat is how every plan is written, wherever it is drafted.
// readingRule asks for the model's reading of a request in one line, which
// the screen pins in the header.
const readingRule = "\n\nYour reading of a request\n- When the owner asks for a change, begin with one short line prefixed Understanding: that states the intended outcome, so the owner can correct it.\n- If two readings would produce different work, ask one short question."

// waitsForYes ends the status of a turn that left something for the owner.
const waitsForYes = "Review and approve to go on."

const planFormat = "\n\nThe blueprint\n- For a blueprint, read the project with the read-only tools and use project-relative paths.\n- The blueprint is the owner's main document: write it in full detail, never as a summary.\n- Write it in plain text in this shape:\n" +
	"# Short name of the plan\n" +
	"## Requirements\n" +
	"- **R1** What must be true, in one line.\n" +
	"  - **C1** WHEN <situation> THEN <what the person sees, reads and gets, and what the program does> because: <the fact it rests on> proof: <task number>\n" +
	"  (cover every part of the owner's request, and what each person meets: the screen, its words and states, and how it feels to use, not only the code)\n" +
	"## Design\n" +
	"- Each decision taken: what, why, and where it lives in the code (files, functions).\n" +
	"- What stays unchanged.\n" +
	"- Ships: the folders people are handed, made by `the command that only builds them, needs no real key or login, and never publishes`, used by `what who gets them runs, with nothing else there`\n" +
	"- Never ships: the secret files, folders or patterns, separated by commas and nothing else, or — when nothing is secret\n" +
	"  (secret means no word of it may reach the people who get this; a file whose words it shows, and the script that makes it, are not secret even though they are not handed over themselves)\n" +
	"  (both lines only when the plan builds, packs or releases something; Mr. Code builds and uses it in a copy himself)\n" +
	"### Project rules for this plan\n" +
	"- \"exact words of the rule\" — FILE:LINE · why it applies, or a mark if it contradicts another rule, only makes sense for another agent, or does not read like the owner\n" +
	"- N lines of these files are not used in this plan.\n" +
	"### Not in this plan\n" +
	"- What was asked or considered and left out, so nothing drops unseen.\n" +
	"## Tasks\n" +
	"- [ ] **1** short name\n" +
	"      serves: R1\n" +
	"      needs: — (or comma-separated task numbers)\n" +
	"      takes: what it uses from those tasks, and the shape both keep to\n" +
	"      touches: comma-separated project paths, every file the scope and the check need changed, and nothing else on the line\n" +
	"      scope: what to get right here, and the skill or connected tool to do it with when one fits\n" +
	"      check: the exact command that proves it (or a script in a ``` block right under the check: line)\n" +
	"      as a user: (only on the last task, when a design was approved) the path from the design's live test this check walks\n" +
	"\nThe shape ends above. How to write it:\n" +
	"\nTasks and requirements\n" +
	"- Use one task when implementation and testing belong together.\n" +
	"- For larger work, end with an integrated acceptance check.\n" +
	"- A task that builds something a person meets is checked against what they meet: the exact words, the states and the path from the design, not only the logic.\n" +
	"- When a design was approved, the last task is the live test as a user: it has an 'as a user:' line naming the path it walks, it serves every requirement, and its check runs the finished product the way a person gets and uses it, start to end, where a command can; what only a look can prove, you see with look_at_app at the end.\n" +
	"\nChecks\n" +
	"- A check runs the way CI runs it (sh -e -o pipefail): every step must succeed and its exit code is the proof. To expect a failure, write it as `! command`.\n" +
	"- Each check proves its own task on the files that exist once that task and the tasks it needs are done; at the end every check runs again, together, on the same files.\n" +
	"- A check fails until its task's work is there: Mr. Code runs it again in a copy with that work taken away, new tests left in, and a check that passes there proves nothing. A build or a file being there is not enough; look for what the scope asks.\n" +
	"- A check starts in the project's root folder, also when it runs a package's own script, so write its paths for the folder each command really runs in.\n" +
	"- It may not name a protected file (.env, keys) or a pattern that could match one.\n" +
	"- A check must leave the project's files as it found them: build output and caches go only in ignored folders.\n" +
	"\nThe end of the work\n" +
	"- When the work is finished and proven it leaves nothing of its own behind: the last task removes the scratch files and scripts, test data and temporary folders the work made, and stops the servers and shells it started, so only what the plan delivers stays.\n" +
	"\nDrafting\n" +
	"- A revised plan keeps every condition, or names it under Not in this plan with the reason.\n" +
	"- In a revised plan, write a finished task that needs no more work as `- [x]` with its check exactly as it was, and it stays finished; with `- [ ]` and a new scope it is done again. A live test from the plan before is not kept as a task of its own: the new last task walks the whole way again from the first screen."

// wrongPlan is how a work turn changes the plan it works on.
const wrongPlan = "\n\nWhen the locked plan itself is wrong" +
	"\n- When the locked plan itself is wrong (a check can never pass, or the owner asks for something it does not cover), send the whole revised plan with propose_plan, written in the plan format below. Keep every word that does not have to change, and explain the change in why." +
	"\n- Every change waits for the owner's yes in the plan card, a corrected check too: end your reply with NEEDS_OWNER: and one sentence on what changed." +
	"\n- Never ask the owner to edit or unlock the plan by hand."

// workToolset is every tool a work turn gets of its own: the project's tools, skills, the conversation search and, to revise the plan the one
// way it is made, propose_plan.
func (m *model) workToolset() []agent.Tool {
	tools := []agent.Tool{m.skillTool(), m.proposePlanTool(func(int) {}), m.keepNoteTool(), m.nameCauseTool(), m.tryToBreakTool(), m.generalRuleTool()}
	if m.beginText("study.md") != "" {
		tools = append(tools, m.restudyTool())
		if _, judged := m.judgedChange(); !judged {
			// Studied before changes were judged; a corrected study needs it.
			tools = append(tools, m.judgeChangeTool())
		}
	}
	if m.beginText("design.md") != "" || m.beginText("design.kept.md") != "" {
		// A decision the work shows wrong goes back to the design.
		tools = append(tools, m.proposeBeginTools(func() int { return 2 }, func(string) {})[1])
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
		return fmt.Errorf("the approved design has a live test as a user, and the plan's last task must be it: add a last task with an 'as a user:' line naming the path from the design it walks, serving every requirement, whose check runs the finished product the way a person gets and uses it")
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
