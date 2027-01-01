package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

// startWork runs a work turn on the open plan, from the plan card, /work or the
// model's start_work. It runs until the plan is proven or the owner is needed;
// what they type meanwhile reaches the next step.
func (m *model) startWork(text string) tea.Cmd {
	if !m.blueprintLocked {
		m.addBlock("notice", "Work", "No plan is approved yet. Say what you want.")
		return nil
	}
	if m.client == nil || m.modelName == "" {
		m.addBlock("notice", "Work", "Connect a model first with /connect.")
		return nil
	}
	if m.busy {
		m.status = "Mr. Code is already working · Esc stops"
		return nil
	}
	if !m.ownWaits() && m.planOutdated() {
		m.addBlock("notice", "The plan comes first", "The design changed, so the plan is revised first and waits for your yes. To keep the plan as it is, type /plan cancel.")
		if text != "" && !strings.HasPrefix(text, agent.NotePrefix) {
			// Main reads the owner's words, and in his instructions that the plan
			// is revised first.
			m.busy = true
			m.status = "Waiting for model · Esc cancels"
			return m.runTurn(text, "plan")
		}
		return m.goOn(followDesign)
	}
	if text == "" {
		text = agent.NotePrefix + "The owner asked for the work on the approved plan. Continue from the proof board."
	}
	plan := m.readSpec()
	if runs, _ := m.evidenceFiles(plan.ID); len(runs) > 0 {
		if words, err := os.ReadFile(m.progressPath(plan.ID)); err == nil {
			m.addBlock("notice", "Where the work stands", string(words))
		}
	}
	m.working, m.workStarted = true, time.Now()
	m.busy = true
	m.status = "Working · Esc stops"
	return m.runTurn(text, "work")
}

// workSummary is the line the header shows while work runs, so the owner
// always knows whether it is moving and on what. Every value comes from the
// evaluator or the clock, never from a cached string.
func (m *model) workSummary() string {
	if !m.working {
		return ""
	}
	task := m.board.NextID
	if task == "" {
		task = m.workTask
	}
	if task == "" && m.board.SpecID != "" && !m.board.Pending {
		task = "looking over the whole"
	} else if task == "" {
		task = "starting"
	} else {
		task = "task " + task
	}
	return fmt.Sprintf("working %s · %s · %s",
		time.Since(m.workStarted).Truncate(time.Second), task, m.board.Count())
}

// startWorkTool lets the model start the work when the owner asks for it in
// plain words. It ends the turn; the work turn starts right after, the same
// as the owner approving the plan card or typing /work. When a drafted plan is
// waiting, it opens the plan card instead: approving stays the owner's own key.
func (m *model) startWorkTool(ready, review func()) agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "start_work",
			Description: "Start or go on with the approved plan, when the owner asks for it in any words. What waits for their yes: this opens its card.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"open_plan":{"type":"boolean","description":"true when the owner asks for the work on the plan that is open already, also while something for the next one waits"}}}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct {
				OpenPlan bool `json:"open_plan"`
			}
			_ = json.Unmarshal(raw, &args)
			// A plain yes is to the card. A study holds the open plan's work only
			// until the owner asks for that work.
			if card, waiting := m.waitingDraft(); waiting && !(card.Kind == "study" && args.OpenPlan) {
				review()
				then := "the work then starts"
				if card.Kind != "" {
					then = "nothing is built before that and a plan"
				}
				return agent.ToolResult{Content: card.waits() + " waits for the owner, who approves it in its card, now open; " + then + ".", EndTurn: true}, nil
			}
			plan := m.readSpec()
			if plan.ID == "" || len(plan.Tasks) == 0 {
				return agent.ToolResult{Content: "No approved plan is open.", IsError: true}, nil
			}
			if m.planOutdated() {
				return agent.ToolResult{Content: "Not started. " + followDesign, IsError: true}, nil
			}
			board, err := m.evaluateSpec(ctx, plan)
			if err != nil {
				return agent.ToolResult{Content: "Could not read the plan's proof: " + err.Error(), IsError: true}, nil
			}
			if !board.Pending && len(board.Judged) > 0 {
				return agent.ToolResult{Content: "The approved plan is already proven: " + board.Summary() + " For more work, propose a new plan.", IsError: true}, nil
			}
			ready()
			return agent.ToolResult{Content: "Starting the work on the approved plan.", EndTurn: true}, nil
		},
	}
}

// asReadField sends the last one again, with not a word changed, so
// a long piece is not written twice.
const asReadField = `"as_read":{"type":"boolean","description":"In place of the text: the one last sent, unchanged"}`

// answerField is Main's word back to the advisors.
const answerField = `"answer":{"type":"string","description":"Only for one more round, on a point that changes the work and that you cannot settle: your answer to what they asked, and what you ask them. Left out: you close the talk"}`

// changesField corrects a piece in place, so one wrong line is one line sent.
const changesField = `"changes":{"type":"array","description":"In place of the text: only what differs from the one last sent or approved. Follow each change to every line it touches, before and after it, and correct those in the same call","items":{"type":"object","properties":{"old":{"type":"string","description":"The words that stand there now, exactly, enough of them to be found once"},"new":{"type":"string","description":"What stands there instead"}},"required":["old","new"]}}`

type wordChange struct{ Old, New string }

// wordChanges is the list, which a model may also send as one change or as text.
type wordChanges []wordChange

func (c *wordChanges) UnmarshalJSON(data []byte) error {
	var text string
	if json.Unmarshal(data, &text) == nil {
		if data = []byte(text); strings.TrimSpace(text) == "" {
			return nil
		}
	}
	var one wordChange
	if json.Unmarshal(data, &one) == nil && one.Old != "" {
		*c = wordChanges{one}
		return nil
	}
	return json.Unmarshal(data, (*[]wordChange)(c))
}

// sentPiece is a study, design or plan as Main last had accepted, waiting for
// the owner or approved, with the chat and the open plan it was sent for.
type sentPiece struct{ chat, plan, text string }

// sentMu: the turn keeps a piece while the screen may forget it.
var sentMu sync.Mutex

// keepSent keeps a piece as last accepted; an empty kind forgets them all.
func (m *model) keepSent(kind string, sent sentPiece) {
	sentMu.Lock()
	defer sentMu.Unlock()
	if kind == "" || m.sentPieces == nil {
		m.sentPieces = map[string]sentPiece{}
	}
	if kind != "" {
		m.sentPieces[kind] = sent
	}
}

// pieceSent is the whole piece Main sends: written whole, as the advisors read
// it, or the last one with only some words changed. A change that does not fit
// is left out and named; the rest are made.
func (m *model) pieceSent(kind, whole string, asRead bool, changes wordChanges) (string, error) {
	_, open, _, _ := m.openPlan()
	if strings.TrimSpace(whole) == "" && len(changes) > 0 {
		base := m.lastPiece(kind, open.ID)
		if base == "" {
			return "", errors.New("there is no " + kind + " to change yet: send it whole")
		}
		whole = base
		var missed []string
		for _, change := range changes {
			// Sent again, a change that is in already is not made twice.
			if change.New != "" && strings.Count(whole, change.New) == 1 && (!strings.Contains(whole, change.Old) || strings.Contains(change.New, change.Old)) {
				continue
			}
			n := strings.Count(whole, change.Old)
			// Spaces at the end of a line are not seen, so the words may come
			// back without them.
			if passage := tools.LooseEnds(change.Old); n == 0 && passage != nil {
				places := passage.FindAllString(whole, -1)
				if n = len(places); n == 1 {
					change.Old = places[0]
				}
			}
			if change.Old == "" || n != 1 {
				missed = append(missed, fmt.Sprintf("These words stand there %d times, not once: %q. Copy them as they stand, with enough around them", n, clipRunes(change.Old, 200)))
				continue
			}
			whole = strings.Replace(whole, change.Old, change.New, 1)
		}
		if len(missed) > 0 {
			if whole == base {
				return "", errors.New("nothing was changed. " + strings.Join(missed, " "))
			}
			return whole, errors.New("These lines could not be applied: " + strings.Join(missed, " "))
		}
	} else if strings.TrimSpace(whole) == "" && asRead {
		whole = cmp.Or(m.sentHere(kind, open.ID), m.beginText("read."+kind))
	}
	return whole, nil
}

// namesIn are the words of a text that name something: a file, an ID, a
// setting, a call.
func namesIn(text string) []string {
	var names []string
	for _, word := range strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._/-", r)
	}) {
		word = strings.Trim(word, "./-")
		if strings.ContainsFunc(word, unicode.IsLetter) && (strings.ContainsAny(word, "._/") || strings.ContainsFunc(word, unicode.IsDigit)) && !slices.Contains(names, word) {
			names = append(names, word)
		}
	}
	return names
}

// stillSaid lists the lines that still name what a correction took away, in the
// piece itself and in the others the owner approved: a changed line is
// followed to what it touches, never left alone.
func (m *model) stillSaid(kind, whole string, changes wordChanges) string {
	var gone []string
	for _, change := range changes {
		kept := namesIn(change.New)
		for _, name := range namesIn(change.Old) {
			if !slices.Contains(kept, name) && !slices.Contains(gone, name) {
				gone = append(gone, name)
			}
		}
	}
	if len(gone) == 0 {
		return ""
	}
	plan, _, _, _ := m.openPlan()
	pieces := map[string]string{"study": m.beginText("study.md"), "design": m.beginText("design.md"), "plan": plan}
	pieces[kind] = whole
	const most = 12
	var out []string
	for _, piece := range []string{"study", "design", "plan"} {
		for _, line := range strings.Split(pieces[piece], "\n") {
			has := namesIn(line)
			for _, name := range gone {
				if slices.Contains(has, name) {
					out = append(out, "\n- "+name+" · "+piece+": "+clipRunes(strings.TrimSpace(line), 160))
					break
				}
			}
		}
	}
	if len(out) == 0 {
		return ""
	}
	more := ""
	if len(out) > most {
		more = fmt.Sprintf("\n- and %d more", len(out)-most)
		out = out[:most]
	}
	return "\n\nYour change took these away, and they still stand here. Correct each one it touches; leave what is right:" + strings.Join(out, "") + more
}

// onlyThat ends a refusal for the words themselves: the rest is kept as sent.
func onlyThat(kind string) string {
	return "\nCorrect only that: propose_" + kind + " with changes, or as_read when its words stay."
}

// sentHere is what was accepted last in this chat, for the same open plan.
func (m *model) sentHere(kind, open string) string {
	sentMu.Lock()
	defer sentMu.Unlock()
	if sent := m.sentPieces[kind]; sent.chat == m.sessionPath && sent.plan == open {
		return sent.text
	}
	return ""
}

// lastPiece is what a change is made in: what waits for the owner, or what
// they approved.
func (m *model) lastPiece(kind, open string) string {
	if sent := m.sentHere(kind, open); sent != "" {
		return sent
	}
	if kind != "plan" {
		text := cmp.Or(m.beginText(kind+".draft.md"), m.beginText(kind+".md"))
		if text == "" && kind == "design" {
			text = m.beginText(replacedDesign)
		}
		return text
	}
	path, _ := m.ownDraft()
	if draft, err := os.ReadFile(path); err == nil && len(draft) > 0 {
		return string(draft)
	}
	text, _, _, _ := m.openPlan()
	return text
}

// proposePlanTool is how the model hands the owner a plan: explicitly, never
// read out of an ordinary reply. A plan that cannot be followed comes back to
// the model with the reason; a good one is saved for the owner's card.
func (m *model) proposePlanTool(proposed func(tasks int)) agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "propose_plan",
			Description: "Send a plan for the owner's yes.\n- A new one, the first time: the whole plan.\n- After that, also when it was refused: changes, only the lines that differ. The rest stays.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"plan":{"type":"string","description":"A new plan, the first time it is sent: whole, in the plan format. After that, refused or not: changes"},` + asReadField + `,` + changesField + `,` + answerField + `,"why":{"type":"string","description":"For a changed plan: at most two plain lines for the owner, why, and what is different for them"},"straight":{"type":"string","description":"Only for a full plan without an approved design: one plain line, which it is: a small change to something that exists, or the owner told you to go straight to the plan"},` + saidFields + `},"required":["unknown","can_undo","undo"]}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (out agent.ToolResult, _ error) {
			if m.launch {
				return agent.ToolResult{Content: "The plan was not saved: " + noFolderYet, IsError: true}, nil
			}
			var args struct {
				Plan, Why, Straight, Answer string
				AsRead                      bool `json:"as_read"`
				Changes                     wordChanges
				saidOfChange
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return agent.ToolResult{Content: "Send the plan as {\"plan\": \"...\", \"unknown\": [], \"can_undo\": true, \"undo\": \"...\"}.", IsError: true}, nil
			}
			// Something new goes into the open plan; a whole one would replace it.
			_, open, _, _ := m.openPlan()
			into := m.newWay() != "" && m.beginText(chosenFile) != ""
			if into && strings.TrimSpace(args.Plan) != "" {
				return agent.ToolResult{Content: "The plan was not saved: a plan is open and this goes into it. Send changes: only the lines that differ or are new.", IsError: true}, nil
			}
			var missed error
			args.Plan, missed = m.pieceSent("plan", args.Plan, args.AsRead, args.Changes)
			if args.Plan == "" && missed != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + missed.Error(), IsError: true}, nil
			}
			defer func() { out.Content += m.stillSaid("plan", args.Plan, args.Changes) }()
			if strings.TrimSpace(args.Plan) == "" {
				return agent.ToolResult{Content: "The plan was not saved: it is empty.", IsError: true}, nil
			}
			unsaved := func(why string) (agent.ToolResult, error) {
				if missed != nil {
					why += "\n" + missed.Error()
				}
				return agent.ToolResult{Content: "The plan was not saved: " + why, IsError: true}, nil
			}
			body, tasks, formErr := m.proposedBlueprint(args.Plan, true)
			if formErr != nil && tasks == 0 {
				return unsaved(formErr.Error() + onlyThat("plan"))
			}
			if m.sessionPath == "" {
				return unsaved("this conversation has no saved session yet.")
			}
			plan := spec.Parse(body)
			unstudied := m.stageOf(body, plan) != ""
			judged := m.judgeChange(ctx, planAreas(plan), args.saidOfChange)
			straightWhy := strings.TrimSpace(args.Straight)
			way, err := m.wayToPlan(ctx, straightWhy, plan, body, judged, false)
			if err != nil {
				return agent.ToolResult{}, err
			}
			if way != "" && (m.beginWaits() || unstudied && straightWhy == "" || strings.HasPrefix(way, notChosen)) {
				// What comes before the plan: its own words wait for it.
				return unsaved(way + ".")
			}
			before, _ := m.judgedChange()
			judged.Faster = judged.Faster || before.Faster
			data, dataWhy, err := m.dataFault(ctx, body, plan, judged)
			if err != nil {
				return unsaved("its approved data could not be read: " + err.Error())
			}
			_, old, _, revising := m.openPlan()
			var faults, notes []string
			if formErr != nil && onlyNoted(formErr) {
				notes = strings.Split(strings.TrimPrefix(formErr.Error(), "\n- "), "\n- ")
			} else if formErr != nil {
				faults = append(faults, strings.TrimPrefix(formErr.Error(), "\n- "))
			}
			if revising && strings.TrimSpace(args.Why) == "" {
				faults = append(faults, "the owner has an open plan, so say in \"why\", in at most two plain lines, why it changes and what is different for them. Their card opens with it")
			}
			if into {
				for _, was := range open.Tasks {
					now, stays := plan.Task(was.ID)
					if stays && (len(was.Touches) == 0 || slices.ContainsFunc(was.Touches, func(file string) bool { return slices.Contains(now.Touches, file) })) {
						continue // corrected, not another task under its number
					}
					if run, ran, err := m.lastCheck(open.ID, was.ID); err != nil {
						return agent.ToolResult{}, err
					} else if was.Done || ran && run.Status == "passed" {
						faults = append(faults, "task "+was.ID+" is built and stays in the plan: new work is a task of its own")
					}
				}
			}
			gap := m.planGap(body)
			if way != "" && strings.Contains(way, gap) {
				gap = ""
			}
			beyond, unseen := "", []string(nil)
			if revising && m.newWay() == fixPlanKind {
				beyond, unseen = fixFault(body, plan, old)
			} else if spec.ReadBlueprint(body).IsFix() {
				beyond, unseen = fixFault(body, plan, spec.Spec{})
			}
			if why := allFaults(append(faults, way, beyond, dataWhy, gap)...); why != "" {
				return unsaved(why + "." + onlyThat("plan"))
			}
			if way, err = m.wayToPlan(ctx, straightWhy, plan, body, judged, true); err != nil {
				return agent.ToolResult{}, err
			} else if way != "" {
				return unsaved(way + ".")
			}
			notes = append(append(notes, unseen...), m.observedFault(body, plan, judged), usersFault(spec.ReadBlueprint(body), judged), m.restsOnNothing(body))
			// Advisors read each plan before the owner does, so one whose tasks
			// changed since the owner saw it is read again.
			if seen, waiting := m.waitingPlan(); waiting && !reflect.DeepEqual(spec.Parse(string(seen.blueprint)).Tasks, spec.Parse(body).Tasks) && !m.advised("plan-changed") {
				m.forgetAdvised("plan")
				m.markAdvised("plan-changed")
			}
			// Its checks are passed: from here on a change is made in it.
			m.keepSent("plan", sentPiece{m.sessionPath, open.ID, body})
			if result, waits := m.advisorsFirst(ctx, "plan", body, args.Answer, "- Clear: you close it. propose_plan without \"answer\", as_read or with changes. Advice you leave out goes under \"Not in this plan\", with why."); waits {
				result.Content += m.notesFor("plan", notes...)
				if missed != nil {
					result.Content += "\n" + missed.Error() + "\nCorrect only those once the plan is saved: propose_plan with changes."
				}
				return result, nil
			}
			// The card says it when nobody studied this; an owner who already
			// chose that is not asked twice.
			straight := m.beginPath("straight")
			if unstudied && m.beginText("skipped") == "" {
				err = writeState(straight, []byte(cmp.Or(straightWhy, m.builtOn(body, plan))), false)
			} else if err = os.Remove(straight); errors.Is(err, os.ErrNotExist) {
				err = nil
			}
			if err != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + err.Error(), IsError: true}, nil
			}
			if err := m.showJudged(ctx, body, old.ID, judged, data); err != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + err.Error(), IsError: true}, nil
			}
			if err := writeState(m.beginPath("why"), []byte(strings.TrimSpace(args.Why)), false); err != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + err.Error(), IsError: true}, nil
			}
			// Last, so a plan said to be not saved has no card.
			if err := m.keepDraft(body); err != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + err.Error(), IsError: true}, nil
			}
			m.forgetAdvised("plan-changed")
			proposed(tasks)
			if missed != nil {
				return agent.ToolResult{Content: "The plan was saved with the lines that fit, and its card waits for the owner with them.\n" + missed.Error() + "\nCorrect only those: propose_plan with changes.", IsError: true}, nil
			}
			hints := m.planHints(spec.Parse(body), body) + m.notesFor("plan", notes...)
			if revising {
				return agent.ToolResult{Content: fmt.Sprintf("Revised plan saved with %s (%s). Its card opens for the owner, with your reason.\nSay what changed in two or three plain sentences; in the work, begin with NEEDS_OWNER:", tasksWord(tasks), cmp.Or(m.planChanges(old, spec.Parse(body)), "no task changes")) + planDetails(old, spec.Parse(body)) + m.unnamedDecisions() + hints, AwaitOwner: hints == ""}, nil
			}
			return agent.ToolResult{Content: fmt.Sprintf("Plan saved with %s. Its card waits for the owner; the work starts at their yes.\nEnd your reply now with two or three plain sentences: what it does.", tasksWord(tasks)) + hints, AwaitOwner: hints == ""}, nil
		},
	}
}

// keepDraft saves the plan that waits and, when it revises the open one, names
// where, so no conversation builds on what it replaces.
func (m *model) keepDraft(body string) error {
	path := m.sessionPath + ".draft.md"
	if _, open, _, ok := m.openPlan(); ok {
		before, work := m.ownDraft()
		work = m.working || work && fileReadable(before)
		if before != path && before != "" {
			_ = os.Remove(before) // The newer revision takes its place.
		}
		marker := open.ID + "\n" + filepath.Base(path)
		if work {
			marker += "\n" + workDraft
		}
		if err := writeState(m.beginPath("revision"), []byte(marker), false); err != nil {
			return err
		}
	}
	return writeState(path, []byte(body), false)
}

// showJudged records what the plan's card shows beside it: how large the change
// is, who uses it, and the data as it is now.
func (m *model) showJudged(ctx context.Context, body, oldPlan string, judged changeSize, data map[string]tools.Input) error {
	dataLines, err := m.showData(ctx, body, oldPlan, data)
	if err != nil {
		return err
	}
	change, err := json.Marshal(judged)
	if err != nil {
		return err
	}
	return errors.Join(m.notePlanFrom(), writeState(m.beginPath(judgedFor), []byte(filepath.Base(m.sessionPath)), false), writeState(m.beginPath(planSize), []byte(m.sizeText(judged)+dataLines), false), writeState(m.beginPath("change.json"), change, false))
}

// planFileMsg is a plan the owner wrote by hand, judged for its card.
type planFileMsg struct {
	about string
	err   error
}

// judgePlanFile judges the owner's own plan as a drafted one is. What it finds
// stands on the card and stops nothing: they wrote it.
func (m *model) judgePlanFile(body string) tea.Cmd {
	return func() tea.Msg {
		ctx, plan := context.Background(), spec.Parse(body)
		judged := m.judgeChange(ctx, planAreas(plan), saidOfChange{owner: true})
		data, why, err := m.dataFault(ctx, body, plan, judged)
		_, old, _, _ := m.openPlan()
		return planFileMsg{why, errors.Join(err, m.showJudged(ctx, body, old.ID, judged, data))}
	}
}

// tasksWord counts tasks in plain English: "1 task", "3 tasks".
func tasksWord(n int) string {
	if n == 1 {
		return "1 task"
	}
	return fmt.Sprintf("%d tasks", n)
}

func provenLine(n int) string {
	if n == 1 {
		return "The check passed on the final files."
	}
	return fmt.Sprintf("All %d checks passed together on the same files.", n)
}
