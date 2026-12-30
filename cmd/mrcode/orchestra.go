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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

type orchestraTaskKey struct{}

// coderReport is how the Coder ends a handoff, wherever in its reply.
var coderReport = regexp.MustCompile(`(?m)^[\s*_#>-]*(READY|NEEDS_MAIN)\b`)

// reportToMain is the Coder's step that ends a handoff.
const reportToMain = "report_to_main"

// advisorRunKey marks a step an advisor takes. It opens no card: only Main
// brings something to the owner.
type advisorRunKey struct{}

var errAdvisorAsks = errors.New("not opened: it needs the owner's yes, and an advisor does not ask them. Name it in your answer and why; Main decides")

// coderRunKey marks a step the Coder takes, apart from Main's own check.
type coderRunKey struct{}

var errOrchestraTaskChanged = errors.New("the next open task changed")

func (m *model) runOrchestra(ctx context.Context, work *agent.Agent, history []provider.Message, text string, events func(agent.JudgeEvent)) (agent.Turn, error) {
	// A lane reports from its own goroutine while Main goes on, so the events
	// are kept under one lock: two lanes never write one list together.
	m.laneInit()
	if m.headless && work.Steer == nil {
		m.steer = make(chan string, 16)
		work.Steer = m.steer
	}
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	spoken := &ownerSpoke{}
	for _, message := range history {
		if message.Role == "user" && !message.Note {
			spoken.add(message.Content)
		}
	}
	spoken.add(text)
	ctx = context.WithValue(ctx, ownerSpokeKey{}, spoken)
	if work.Steer != nil && m.steer != nil {
		defer m.lanes.listen(&laneTurn{ctx: ctx, fail: fail, steer: m.steer})()
		work.About = m.lanes.aboutNote
		onSteer := work.OnSteer
		work.OnSteer = func(text string) {
			m.lanes.read(text)
			spoken.add(text)
			if onSteer != nil {
				onSteer(text)
			}
		}
	}
	var eventsMu sync.Mutex
	// The Coder's steps and Main's are told one at a time.
	var stepsMu sync.Mutex
	if told := work.OnToolCall; told != nil {
		work.OnToolCall = func(call provider.ToolCall) {
			stepsMu.Lock()
			defer stepsMu.Unlock()
			told(call)
		}
	}
	if told := work.OnToolResult; told != nil {
		work.OnToolResult = func(call provider.ToolCall, result agent.ToolResult, err error) {
			stepsMu.Lock()
			defer stepsMu.Unlock()
			told(call, result, err)
		}
	}
	// Main's own steps are counted while nobody works beside it.
	idle, shown := m.idleWatch(ctx, "You"), work.OnToolResult
	work.OnToolResult = func(call provider.ToolCall, result agent.ToolResult, err error) {
		if shown != nil {
			shown(call, result, err)
		}
		if call.Role == "" && !m.lanes.working() {
			idle(call, err)
		}
	}
	emitRole := func(role, model, kind, text string) {
		if events == nil {
			return
		}
		eventsMu.Lock()
		defer eventsMu.Unlock()
		events(agent.JudgeEvent{Role: role, Model: model, Kind: kind, Text: text})
	}
	var talkTools []agent.Tool
	if m.reviewTools != nil {
		for _, spec := range m.reviewTools.Specs() {
			talkTools = append(talkTools, m.reviewTools.Lookup(spec.Name))
		}
	}
	var teamSession func() string
	mainTools := slices.Clone(talkTools)
	if m.coderModel == "" && work.Tools != nil {
		mainTools = mainTools[:0]
		for _, spec := range work.Tools.Specs() {
			mainTools = append(mainTools, work.Tools.Lookup(spec.Name))
		}
	} else {
		// With a Coder, Main keeps every tool that reads, talks or steers the
		// work (the plan card, starting work, opening a project, asking the
		// owner); only the tools that change the project go to the Coder.
		for _, tool := range talkTools {
			if work.Tools != nil && work.Tools.Lookup(tool.Spec().Name) != nil {
				mainTools = slices.DeleteFunc(mainTools, func(t agent.Tool) bool { return t.Spec().Name == tool.Spec().Name })
			}
		}
		if work.Tools != nil {
			for _, spec := range work.Tools.Specs() {
				// In conversation Main carries out the owner's direct orders.
				if readTools[spec.Name] || workTools[spec.Name] || work.PlanID == "" {
					mainTools = append(mainTools, work.Tools.Lookup(spec.Name))
				}
			}
		}
	}
	if name := work.SessionID; name != nil {
		// A new chat is named as Main saves it, while the team reads beside it:
		// Main alone asks for the name, and the others take the last one.
		var named atomic.Value
		named.Store(name())
		work.SessionID = func() string {
			id := name()
			named.Store(id)
			return id
		}
		teamSession = func() string { return named.Load().(string) }
	}
	role := *work
	role.SessionID = teamSession
	// How a plan is written and revised is Main's alone.
	role.Instructions = withoutGuide(forTheTeam.Replace(strings.Replace(role.Instructions, m.planShape(), "", 1)))
	// The verifier holds the original tools and callbacks from the shared driver.
	// Only Main's verification call can run a shell command in an Orchestra turn.
	// mainCommand readies a command of Main's own to run beside the Coders;
	// it is there while the plan's work runs.
	var mainCommand func(json.RawMessage) func(context.Context) (agent.ToolResult, error)
	var fatal error
	handoffs := 0
	var consultations atomic.Int64
	// What the owner said in this turn, also read by advisors at work beside it.
	var said atomic.Value
	said.Store(text)
	steered := work.OnSteer
	work.OnSteer = func(words string) {
		if before := said.Load().(string); strings.HasPrefix(before, agent.NotePrefix) {
			said.Store(words)
		} else if !strings.HasPrefix(words, agent.NotePrefix) {
			said.Store(before + "\n\n" + words)
		}
		if steered != nil {
			steered(words)
		}
	}
	// The questions the advisors have, so none is read twice on the same files.
	var askedMu sync.Mutex
	asked := map[string]*bgLane{}
	talks := map[string]int{} // rounds asked about one task since the owner spoke
	delegating := false
	work.Instructions += "\n\nThe team\n- You are Main. You lead, you see the whole, and you decide." +
		"\n- The same piece comes back again, refused or failed: stop, look at all of it together, then decide: correct all of it at once, take another way, or ask the owner."
	switch {
	case work.Tools.Lookup("propose_plan") == nil: // a talk that only reads
	case m.coderModel != "":
		work.Instructions += "\n- During the work the Coder builds what you hand over; files change through the Coder. It knows the plan, its task and your words." + conductsCoder
	default:
		work.Instructions += "\n- You build." + repairWay
	}
	if len(m.judgeModels) > 0 {
		work.Instructions += advisorsRule
	} else if m.reviewTools != nil {
		work.Instructions += "\n- Stuck, or a hard task ahead: consult_specialist."
	}
	work.Instructions += m.teamMethod()
	if work.Drive && work.Tools.Lookup("propose_plan") != nil {
		// Beside the instructions, so they stay the same and the cache holds.
		work.Here += m.workWords()
	}
	work.Effort = m.effortOf("Main", work.Model, work.Drive)
	if work.Drive {
		m.keepAllotted()
	}
	available := slices.Clone(m.modelCatalog)
	loadModels := func(ctx context.Context) ([]openai.Model, error) {
		if len(available) == 0 && m.client != nil {
			var err error
			available, err = m.client.Models(ctx)
			return available, err
		}
		return available, nil
	}
	approved := make(map[[2]string]bool)
	allowModel := func(ctx context.Context, purpose, id string) error {
		key := [2]string{purpose, id}
		if id == work.Model {
			return nil
		}
		if allowed, asked := approved[key]; asked {
			if allowed {
				return nil
			}
			return errors.New("owner declined this model assignment; continue with Main")
		}
		models, err := loadModels(ctx)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(models, func(entry openai.Model) bool { return entry.ID == id }) {
			return errors.New("pick a model from the active provider catalog")
		}
		if m.project == nil || m.project.ApproveCommand == nil {
			return errors.New("this extra model needs owner approval")
		}
		ok, err := m.project.ApproveCommand(ctx, "Assign model", "Role: "+purpose+"\nModel: "+id+"\nFolder: "+m.root+"\nMain asks for this model. It is not in your team.")
		if err != nil {
			return err
		}
		approved[key] = ok
		if !ok {
			return errors.New("owner declined this model assignment")
		}
		return nil
	}
	if m.client != nil || len(available) != 0 {
		mainTools = append(mainTools, orchestraTool("find_team_models", "Find models to choose from.", []string{"query"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct{ Query string }
			if err := json.Unmarshal(raw, &args); err != nil {
				return agent.ToolResult{}, err
			}
			models, err := loadModels(ctx)
			if err != nil {
				return agent.ToolResult{}, err
			}
			var matches []string
			for _, entry := range models {
				if strings.Contains(strings.ToLower(entry.ID+" "+entry.Name), strings.ToLower(strings.TrimSpace(args.Query))) {
					matches = append(matches, entry.ID)
					if len(matches) == 12 {
						break
					}
				}
			}
			if len(matches) == 0 {
				return agent.ToolResult{Content: "No models matched that search."}, nil
			}
			return agent.ToolResult{Content: strings.Join(matches, "\n")}, nil
		}))
	}
	if m.reviewTools != nil {
		var names []string
		for name := range m.specialists {
			names = append(names, name)
		}
		slices.Sort(names)
		if len(names) > 0 {
			work.Instructions += "\n- Specialists the owner set: " + strings.Join(names, ", ") + "."
		}
		mainTools = append(mainTools, orchestraTool("consult_specialist", "Ask for another view. role=advisors: all the owner's advisors at once. role=reader: he searches the project for you and brings back only the places, so what he opens does not fill your context; ask for all you look for at once. role=main: a fresh view, when no advisors are set. Or a model by its ID.", []string{"role", "question"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct{ Role, Question string }
			if err := json.Unmarshal(raw, &args); err != nil {
				return agent.ToolResult{}, err
			}
			if strings.TrimSpace(args.Question) == "" {
				return agent.ToolResult{}, errors.New("provide a focused question for the advisor")
			}
			ids := []string{m.specialists[args.Role]}
			label := "Specialist · " + args.Role
			switch {
			case ids[0] != "":
			case args.Role == "reader":
				label, ids = readerRole, []string{work.Model}
			case args.Role == "advisors" || slices.Contains(m.judgeModels, args.Role):
				label, ids = "Advisor", slices.Clone(m.judgeModels)
				if args.Role != "advisors" {
					ids = []string{args.Role}
				}
				if len(ids) == 0 {
					return agent.ToolResult{Content: "No advisors are set. Continue, or ask a model by its ID.", IsError: true}, nil
				}
			default:
				label = "Advisor"
				id := strings.TrimSpace(args.Role)
				if id == "" || id == "main" {
					id = work.Model
				}
				if id == work.Model && len(m.judgeModels) > 0 {
					// Main is not a second opinion on itself when the owner set advisors.
					return agent.ToolResult{Content: "The owner's advisors are " + strings.Join(m.judgeModels, ", ") + ": ask them (role=advisors).", IsError: true}, nil
				}
				if err := allowModel(ctx, "Advisor", id); err != nil {
					return agent.ToolResult{Content: err.Error(), IsError: true}, nil
				}
				ids = []string{id}
			}
			question := "What the owner said:\n" + ownerWords(history, said.Load().(string))
			if work.Drive {
				// They have the plan and read the files: only the point goes.
				question = "What the owner said last:\n" + lastWords(history, said.Load().(string))
				if work.Part != nil {
					question += m.taskPoint(m.readSpec(), work.Part())
				}
			}
			question += "\n\n" + askedLine + args.Question
			// The advisors work in a lane: Main stays free while they read, and
			// the owner's words reach Main while they do.
			prefix := fmt.Sprintf("specialist-%d-", consultations.Add(1))
			same := strings.Join(append(ids, strings.TrimSpace(args.Question), m.project.Workspace(ctx)), "\x00")
			askedMu.Lock()
			l := asked[same]
			if l != nil {
				askedMu.Unlock()
				return m.readingOf(ctx, l, role.Steer, "The "+label+" is still reading it."), nil
			}
			about := label + "\x00" + said.Load().(string)
			if work.Drive && work.Part != nil {
				about += "\x00" + work.Part()
			}
			if label != readerRole && talks[about] >= roundsMost {
				askedMu.Unlock()
				return agent.ToolResult{Content: fmt.Sprintf("Not asked: this talk had its %d rounds. You have their answers: decide, and go on. What only the owner can settle goes to them.", roundsMost), IsError: true}, nil
			}
			talks[about]++
			l = m.openLane(context.WithoutCancel(ctx), label, "", false, func(ctx context.Context) (agent.ToolResult, error) {
				reading := m.consult(ctx, &role, label, ids, question, prefix, false, nil, emitRole)
				return agent.ToolResult{Content: reading.Said}, nil
			})
			asked[same] = l
			askedMu.Unlock()
			waits := ""
			if work.Tools != nil && work.Tools.Lookup("wait_lane") != nil {
				waits = " wait_lane with \"" + l.id + "\" waits for it."
			}
			return agent.ToolResult{Content: "The " + label + " " + l.id + " is reading; the answer comes to you." + waits}, nil
		}))
	}
	plan := m.readSpec()
	if work.PlanID != "" && len(plan.Tasks) != 0 {
		// Each Coder lane and its check get their own plan gate: the shared
		// closures from Main's turn hold one task and one file snapshot, and
		// an asynchronous lane calling them beside Main's turn races on them.
		m.laneInit()
		shared := &m.lanes.together
		newGate := func() *agent.Agent {
			gate := role
			m.drivePlan(&gate, plan)
			// While Mr. Code's own check runs, no model changes files: the check
			// must see stable files. The check's own command is marked, and the
			// owner's own command is theirs, so neither is refused.
			driveBefore := gate.BeforeTool
			gate.BeforeTool = func(ctx context.Context, call provider.ToolCall) error {
				if err := checkGate(ctx, m, call); err != nil {
					return err
				}
				if projectChange(call) {
					var judged func()
					ctx, judged = shared.judge(ctx)
					defer judged()
				}
				return driveBefore(ctx, call)
			}
			return &gate
		}
		// A task keeps its gate for the whole turn, so what the owner said no
		// to in it is not asked again.
		gates := map[string]*agent.Agent{}
		gateOf := func(task string) *agent.Agent {
			shared.gate.Lock()
			defer shared.gate.Unlock()
			if gates[task] == nil {
				gates[task] = newGate()
			}
			return gates[task]
		}
		// besideOthers runs an agent's steps beside the Coders at work: a check
		// of its own task waits for files no one is changing, as Mr. Code's
		// does. No task is Main's own command.
		besideOthers := func(who, gate *agent.Agent, task *spec.Task) {
			var now *coderStep
			end := func() {}
			own := spec.Task{}
			if task != nil {
				own = *task
			}
			who.BeforeTool = func(ctx context.Context, call provider.ToolCall) error {
				now, end = nil, func() {}
				if projectChange(call) {
					var err error
					if runs, _ := m.isCheckOf(own, call); task != nil && runs {
						if end, err = shared.hold(ctx); err == nil {
							if err = m.settleShared(ctx, own); err != nil {
								end()
							}
						}
					} else {
						now, end, err = shared.change(ctx, own.ID, call.Name != "write_file" && call.Name != "edit_file")
					}
					if err != nil {
						return err
					}
				}
				if err := gate.BeforeTool(ctx, call); err != nil {
					end()
					return err
				}
				return nil
			}
			who.ToolContext = func(ctx context.Context, call provider.ToolCall) context.Context {
				ctx = context.WithValue(ctx, coderStepKey{}, now)
				step := ctx
				// Its own check runs on still files, in no box of this kind.
				if _, alone := m.isCheckOf(own, call); task == nil || !alone {
					ctx = tools.KeepOut(ctx, m.filesInWork(own.ID))
				}
				return tools.NotMine(gate.ToolContext(ctx, call), func(file string) bool {
					owner := m.besideOwns(m.readSpec(), own, file)
					its, _ := shared.ranBeside(step, owner)
					return owner != "" && its
				})
			}
			who.AfterTool = func(ctx context.Context, call provider.ToolCall, result *agent.ToolResult) error {
				defer end()
				if projectChange(call) {
					var judged func()
					ctx, judged = shared.judge(ctx)
					defer judged()
				}
				return gate.AfterTool(ctx, call, result)
			}
		}
		// Main's own command is judged for as long as it runs, by a gate of its
		// own, so Main can go on meanwhile.
		mainCommand = func(raw json.RawMessage) func(context.Context) (agent.ToolResult, error) {
			shared.gate.Lock()
			gate := newGate()
			shared.gate.Unlock()
			return func(ctx context.Context) (agent.ToolResult, error) {
				var ends error
				runner := *gate
				besideOthers(&runner, gate, nil)
				runner.OnToolCall, runner.OnToolResult = nil, nil
				judged := runner.AfterTool
				runner.AfterTool = func(ctx context.Context, call provider.ToolCall, result *agent.ToolResult) error {
					ends = judged(ctx, call, result)
					return ends
				}
				l, _ := ctx.Value(laneKey{}).(*bgLane)
				if record := runner.RecordExecution; record != nil {
					runner.RecordExecution = func(run provider.Execution) error {
						if l.waitedFor() {
							// The tool that waits returns it, and it is recorded there.
							return nil
						}
						err := record(run)
						ends = errors.Join(ends, err)
						return err
					}
				}
				result, err := runner.RunTool(ctx, provider.ToolCall{ID: "main-command", Name: "run_command", Arguments: raw, Role: "Main"})
				if err != nil && ends == nil {
					// A command that fails is an answer to Main, never the turn's end.
					result.Content, result.IsError = err.Error()+"\n"+result.Content, true
				}
				return result, ends
			}
		}
		// The Coder reports to Main, and only Main asks the owner.
		coderTools := slices.DeleteFunc(slices.Clone(talkTools), func(t agent.Tool) bool {
			return t.Spec().Name == "ask_owner" || t.Spec().Name == "ask_secret"
		})
		for i, t := range coderTools {
			if t.Spec().Name == "use_skill" {
				coderTools[i] = m.skillsFor(false)
			}
		}
		for _, name := range []string{"write_file", "edit_file", "run_command", "git", "look_at_app", "browser", "computer"} {
			if tool := role.Tools.Lookup(name); tool != nil && !slices.ContainsFunc(coderTools, func(t agent.Tool) bool { return t.Spec().Name == name }) {
				coderTools = append(coderTools, tool)
			}
		}
		coderTools = append(coderTools, orchestraTool(reportToMain, "Your report to Main. It ends your part of the task.\n- report: what you changed, what still fails, and anything you saw that breaks the plan or the owner's words.\n- needs_main: only when you cannot go on: what stops you, a file you need or a question.", []string{"report", "needs_main?"}, func(_ context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct {
				Report string `json:"report"`
				Needs  string `json:"needs_main"`
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return agent.ToolResult{}, err
			}
			said := strings.TrimSpace(args.Report)
			if needs := strings.TrimSpace(args.Needs); needs != "" {
				said = "NEEDS_MAIN: " + needs + "\n" + said
			} else if said == "" {
				return agent.ToolResult{Content: "The report is empty: say what you changed.", IsError: true}, nil
			} else if !coderReport.MatchString(said) {
				said = "READY: " + said
			}
			return agent.ToolResult{Content: said, EndTurn: true}, nil
		}))
		coderRegistry, err := agent.NewToolRegistry(coderTools...)
		if err != nil {
			return agent.Turn{}, err
		}
		// coderFor is the Coder's model: the owner's Coder when one is set,
		// never replaced by Main; with none set, Main, or a catalog model the
		// owner says yes to.
		coderFor := func(ctx context.Context, named string) (string, error) {
			coderID := strings.TrimSpace(named)
			if m.coderModel != "" && coderID != "" && coderID != m.coderModel {
				return "", errors.New("the owner set the Coder: " + m.coderModel + ". Leave model_id blank; only the owner changes it, in /team")
			}
			if coderID == "" {
				coderID = m.coderModel
				if coderID == "" {
					coderID = work.Model
				}
			}
			if coderID != m.coderModel {
				if err := allowModel(ctx, "Coder", coderID); err != nil {
					return "", err
				}
			}
			return coderID, nil
		}
		// A model its provider lists without tools builds only when the owner
		// says so; once it has used a tool, its record answers.
		mayBuild := func(ctx context.Context, id string) error {
			if !m.capabilityOf("Coder", id).noTools {
				return nil
			}
			key := [2]string{"tools", id}
			allowed, asked := approved[key]
			if !asked && m.project != nil && m.project.ApproveCommand != nil {
				var err error
				if allowed, err = m.project.ApproveCommand(ctx, "Assign model", "Role: Coder\nModel: "+id+"\nIts provider lists it without tools, so it may not be able to change files. No to choose another in /team."); err != nil {
					return err
				}
				approved[key] = allowed
			}
			if allowed {
				return nil
			}
			return errors.New(id + " takes no tools, as its provider lists it, and the owner did not say to build with it. Only the owner changes a model: tell them with NEEDS_OWNER: to choose another in /team")
		}
		// lane is one Coder's handoff: what goes to Main.
		type lane struct {
			task   spec.Task
			result agent.ToolResult
			err    error  // stops the turn
			said   string // a failure, shown when every Coder is done
		}
		builders := map[string]string{} // the model that built each task
		// runCoder hands one task to a Coder. In a batch several work at once:
		// one end line comes when all are done.
		runCoder := func(ctx context.Context, task spec.Task, instructions, coderID, brief, prefix string, batch bool) lane {
			gate := gateOf(task.ID)
			screens := ""
			if visualKind(m.projectKind()) {
				screens = "\n- Screens: the skill " + appDesign + " and the owner's own design skills, within the approved design. The owner's win. Questions and pictures for the owner go to Main."
			}
			var servers []string
			if len(m.connectedTools()) > 0 {
				servers = []string{"and those of the connected servers"}
			}
			coder := agent.Agent{Effort: m.effortOf("Coder", coderID, work.Drive), Provider: m.memberProvider(coderID, work.Provider), Model: coderID, Tools: coderRegistry, Connected: role.Connected, ContextBytes: m.orchestraBudget(coderID), SessionID: role.SessionID, Lock: role.Lock,
				// The same steps as Main's tools: the plan's own check runs as
				// approved with the plan, and a large result is saved, not sent.
				Spill: role.Spill,
				Instructions: m.asRole(role.Instructions, "- You are Mr. Code's Coder. Main leads and talks with the owner. You build one task."+screens, coderRegistry, servers...) + "\n\nYour work" +
					"\n- Do what Main asks, in the files your task lists, also in a note while you work." + repairWay +
					"\n- Finished, or you cannot go on: report_to_main." +
					"\n- Main reads your work after it, then its check runs once." + m.coderServers() + m.coderMethod(coderID)}
			besideOthers(&coder, gate, &task)
			// Its words go to Main as they are; an empty reply is asked for again.
			coder.CheckResponse = func(string) error { return nil }
			observeOrchestraAgent(&coder, work, "Coder", prefix)
			defer m.memberScreen(ctx, &coder, "Coder")()
			coder.Yield = func() bool {
				l, _ := ctx.Value(laneKey{}).(*bgLane)
				return l != nil && l.held(ctx)
			}
			line, unread := m.lanes.hears(task.ID)
			coder.Steer = line
			// The Coder's words show live under its own name; Coders side by
			// side show their steps, as their words would run together.
			if !batch {
				// Its words show live while Main waits for it; while Main talks
				// with the owner the two would run together.
				l, _ := ctx.Value(laneKey{}).(*bgLane)
				alone := func(say func(string)) func(string) {
					if say == nil || l == nil {
						return say
					}
					return func(text string) {
						if l.waitedFor() {
							say(text)
						}
					}
				}
				live := func(kind string, say func(string)) func(string) {
					if say == nil || m.headless || m.streamQueue == nil {
						return say
					}
					who := provider.ToolCall{Role: "Coder", Model: coderID}
					return func(text string) { m.streamQueue <- streamMsg{kind: kind, text: text, call: who} }
				}
				coder.OnText, coder.OnThinking = alone(live("text", role.OnText)), alone(live("thinking", role.OnThinking))
			}
			// A long build keeps the owner told, as Main does.
			heard := newOwnerHeard()
			coder.Progress = func(ctx context.Context, messages []provider.Message) (string, bool, error) {
				if err := m.dataHeld(ctx, plan, false); err != nil {
					return "", true, err
				}
				return heard.note(messages), true, nil
			}
			memory := coderMemory(coderID, plan.ID, m.sessionPath, task.ID)
			var changes []string
			ran := false // a command of its own can change files too
			reported, failed := "", ""
			showResult := coder.OnToolResult
			idle := m.idleWatch(ctx, "The Coder of task "+task.ID, task.ID)
			coder.OnToolResult = func(call provider.ToolCall, result agent.ToolResult, err error) {
				if showResult != nil {
					showResult(call, result, err)
				}
				idle(call, err)
				if err != nil || result.IsError {
					command, _ := commandFromArgs(call.Arguments)
					failed = strings.TrimSpace(call.Name + " " + firstLineOf(command))
					return
				}
				if call.Name != reportToMain {
					failed = ""
				}
				switch call.Name {
				case reportToMain:
					if reported = result.Content; coder.OnText != nil {
						coder.OnText(reported)
					}
				case "write_file", "edit_file":
					changes = append(changes, firstLineOf(result.Content))
				case "run_command", "git":
					ran = true
				}
			}
			shared.gate.Lock()
			earlier := m.coderHistory[memory]
			shared.gate.Unlock()
			if len(earlier) == 0 { // Told once a task; it stays in the Coder's own messages.
				brief += m.usersOf(ctx, task)
			}
			taskCtx := context.WithValue(ctx, orchestraTaskKey{}, task.ID)
			turn, err := coder.RunTurn(tools.FromCoder(context.WithValue(taskCtx, coderRunKey{}, true), task.ID), earlier, instructions+"\n\n"+brief)
			if reported != "" {
				if turn.AssistantText = reported; failed != "" {
					turn.AssistantText += "\nIts last step before the report did not pass: " + failed
				}
			}
			missed := unread()
			if len(turn.Messages) > 0 {
				shared.gate.Lock()
				if m.coderHistory == nil {
					m.coderHistory = map[string][]provider.Message{}
				}
				m.coderHistory[memory] = turn.Messages
				shared.gate.Unlock()
			}
			var editReport string
			if len(changes) > 0 {
				editReport = "\nRecorded edits" + map[bool]string{true: fmt.Sprintf(" (the last 8 of %d)", len(changes))}[len(changes) > 8] + ":\n" + strings.Join(changes[max(0, len(changes)-8):], "\n")
			}
			editReport += missed
			if !turn.Yielded {
				editReport += m.endShellsOf(task.ID)
			}
			if err != nil {
				if ctx.Err() == nil && !batch {
					emitRole("Coder", coder.Model, "error", friendlyError(err))
				}
				// Stopping and the owner's own no end the turn; every other
				// Coder failure goes back to Main to decide.
				// So does a plan its model has no room for.
				var room *agent.LockRoom
				if ctx.Err() != nil || errors.Is(err, errDeclined) || errors.Is(err, errNobodyAllows) || errors.As(err, &room) {
					return lane{task: task, err: fmt.Errorf("Coder %s: %w", coderID, err)}
				}
				return lane{task: task, said: friendlyError(err), result: agent.ToolResult{Content: fmt.Sprintf("Coder %s did not finish the handoff of task %s: %s%s\nInspect the saved files. If another handoff is needed, write a focused next instruction for this same task based on what remains.", coderID, task.ID, friendlyError(err), editReport), IsError: true}}
			}
			// Side by side, one end line comes when every Coder is done, so the
			// screen shows a Coder working while any still does.
			if !batch && len(m.buildingNow()) < 2 {
				emitRole("Coder", coder.Model, "end", "")
			}
			if turn.Yielded {
				return lane{task: task, result: agent.ToolResult{Content: fmt.Sprintf("The Coder %s stopped between two steps of task %s. Everything it did is saved and it remembers it.%s", coderID, task.ID, editReport)}}
			}
			report := fmt.Sprintf("Coder %s: %s%s", coderID, turn.AssistantText, editReport)
			// A Coder that asks for Main goes back to Main to decide. One that
			// paused may have finished the work: the check says.
			if found := coderReport.FindStringSubmatch(turn.AssistantText); len(found) > 0 && found[1] == "NEEDS_MAIN" || turn.NeedsOwner && len(changes) == 0 && !ran {
				return lane{task: task, result: agent.ToolResult{Content: report, IsError: true}}
			}
			if !coderReport.MatchString(turn.AssistantText) && len(changes) == 0 && !ran {
				return lane{task: task, result: agent.ToolResult{Content: report + "\nThe Coder changed no file and did not say it is finished. If the task is done, check_task; no new handoff is needed."}}
			}
			return lane{task: task, result: agent.ToolResult{Content: report + "\nIts check has not run. Read the work: right, check_task; wrong, hand back what you found."}}
		}
		// checkTask runs the task's exact check, when Main has read the work.
		checkTask := func(ctx context.Context, task spec.Task, coderID, prefix string) (agent.ToolResult, error) {
			taskCtx := context.WithValue(ctx, orchestraTaskKey{}, task.ID)
			command, _ := json.Marshal(map[string]string{"command": task.Check})
			var fatal error
			gate := gateOf(task.ID)
			verifier := *gate
			release, err := shared.hold(ctx)
			if err == nil {
				defer release()
				err = m.settleShared(ctx, task)
			}
			if err != nil {
				return agent.ToolResult{}, err
			}
			emitRole("Mr. Code", "", "verify", checkingLine(task.ID, task.Check))
			verifier.AfterTool = func(ctx context.Context, call provider.ToolCall, result *agent.ToolResult) error {
				shared.gate.Lock()
				defer shared.gate.Unlock()
				fatal = gate.AfterTool(ctx, call, result)
				return fatal
			}
			verifier.RecordExecution = func(run provider.Execution) error {
				fatal = errors.Join(fatal, gate.RecordExecution(run))
				return fatal
			}
			checked := m.startsCheck(ctx)
			result, err := verifier.RunTool(taskCtx, provider.ToolCall{ID: prefix + "proof", Name: "run_command", Arguments: command, Role: ownName})
			checked()
			if run := result.Execution; run != nil && run.ExitCode != nil {
				if err == nil && !result.IsError && *run.ExitCode == 0 {
					// Its check passed: nothing of it is carried any further.
					shared.gate.Lock()
					delete(m.coderHistory, coderMemory(coderID, plan.ID, m.sessionPath, task.ID))
					shared.gate.Unlock()
				}
				m.sawHandoff(task.ID, coderID, err == nil && !result.IsError)
			}
			said := work.Shorten(result.Content, m.checkRoom(1))
			if err != nil {
				if fatal == nil && (errors.Is(err, errOrchestraTaskChanged) || result.Execution != nil && result.Execution.Status == "failed" && result.Execution.ExitCode != nil) {
					return agent.ToolResult{Content: "Mr. Code's check: " + err.Error() + "\n" + said, IsError: true}, nil
				}
				fatal = fmt.Errorf("Main could not verify task %s: %w", task.ID, err)
				return agent.ToolResult{Content: "Mr. Code's check: " + said}, fatal
			}
			return agent.ToolResult{Content: "Mr. Code's check: " + said, IsError: result.IsError}, nil
		}
		mainTools = append(mainTools, orchestraTool("delegate_task", "Hand a task of the plan to the Coder. Its report comes to you: read the work, then check_task.\n- A repair: say what was found and where, not the whole task again. A finished task you found wrong opens again.\n- model_id: empty, for the owner's Coder. Another model: only when none is set, with their yes.\n- files: a file the task needs beyond its list, separated by commas. The owner is asked for you.", []string{"task_id", "instructions?", "model_id?", "files?"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct {
				ID           string `json:"task_id"`
				Instructions string
				ModelID      string `json:"model_id"`
				Files        string
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return agent.ToolResult{}, err
			}
			if delegating {
				return agent.ToolResult{Content: "Not handed over: another handoff is being made.", IsError: true}, nil
			}
			plan := m.readSpec()
			if strings.TrimSpace(args.Instructions) == "" {
				args.Instructions = m.keptWords[plan.ID+"/"+args.ID]
			}
			if strings.TrimSpace(args.Instructions) == "" {
				return agent.ToolResult{Content: "Not handed over: it has no instructions.", IsError: true}, nil
			}
			board, err := m.evaluateSpec(ctx, plan)
			if err != nil {
				fatal = err
				return agent.ToolResult{}, err
			}
			if work.Drive && !board.Pending {
				if opened, err := m.openForRepair(ctx, plan, args.ID, ""); err != nil {
					return agent.ToolResult{}, err
				} else if opened {
					if board, err = m.evaluateSpec(ctx, plan); err != nil {
						return agent.ToolResult{}, err
					}
				}
			}
			task, found := plan.Task(args.ID)
			// A finished task Main found wrong is open again.
			if work.Drive && board.Pending && found && !task.Unproved && slices.ContainsFunc(board.Rows, func(r taskRow) bool { return r.ID == task.ID && r.Passed }) {
				if err := m.recordExecution(provider.Execution{Plan: plan.ID, Task: task.ID, Command: task.Check, Status: reopenedStatus, Workspace: m.project.Workspace(ctx), By: "main", ProofVersion: currentProofVersion}); err != nil {
					return agent.ToolResult{}, err
				}
				if board, err = m.evaluateSpec(ctx, plan); err != nil {
					return agent.ToolResult{}, err
				}
			}
			// The owner can want another open task first. It builds alone, held
			// to its own files and check; what broke is always mended first.
			first := found && args.ID != board.NextID && !board.Reopened && task.Check != "" && slices.Contains(board.Ready, args.ID)
			if m.coderLaneActive() {
				if why := m.joins(plan, board, args.ID); why != "" {
					return agent.ToolResult{Content: coderBusy + " Task " + args.ID + " cannot start beside it: " + why + ".", IsError: true}, nil
				}
			}
			if !work.Drive || !board.Pending {
				return agent.ToolResult{Content: "Not handed over: " + noTaskOpen + ".", IsError: true}, nil
			}
			if !found || args.ID != board.NextID && !first {
				return agent.ToolResult{Content: "Not handed over: task " + args.ID + " is not ready. Ready now: " + strings.Join(slices.Compact(append([]string{board.NextID}, board.Ready...)), ", ") + ".", IsError: true}, nil
			}
			var more []string // what Main asks for beyond the task's own files
			for _, file := range strings.Split(args.Files, ",") {
				if file = strings.TrimSpace(file); file != "" && !allowedNow(plan, task, board.Reopened)(file) {
					more = append(more, file)
				}
			}
			if len(more) > 0 {
				if opened, err := m.openForTask(ctx, plan, task, more, "\nMain asks for it."); err != nil {
					return agent.ToolResult{}, err
				} else if !opened {
					return agent.ToolResult{Content: "Not handed over: " + strings.Join(more, ", ") + " was not opened to task " + task.ID + ". Find a way within its files, or bring it to the owner with NEEDS_OWNER:.", IsError: true}, nil
				}
				plan = m.readSpec()
				task, _ = plan.Task(args.ID)
			} else if why := m.failedWords(plan.ID, task, args.Instructions); why != "" {
				return agent.ToolResult{Content: why, IsError: true}, nil
			}
			coderID, err := coderFor(ctx, args.ModelID)
			if err == nil {
				err = mayBuild(ctx, coderID)
			}
			if err != nil {
				return agent.ToolResult{Content: err.Error(), IsError: true}, nil
			}
			if why := m.mendWaits(); board.Reopened && why != "" {
				return agent.ToolResult{Content: why, IsError: true}, nil
			}
			delegating = true
			defer func() { delegating = false }()
			delete(m.keptWords, plan.ID+"/"+task.ID)
			m.handOver(plan.ID, task.ID, args.Instructions)
			handoffs++
			prefix := fmt.Sprintf("orchestra-%d-", handoffs)
			emitRole("Coder", coderID, "start", "Task "+task.ID+": "+task.Name)
			builders[task.ID] = coderID
			play := func(ctx context.Context) (agent.ToolResult, error) {
				done := runCoder(ctx, task, args.Instructions, coderID, m.taskBrief(plan, board, task), prefix, false)
				return done.result, done.err
			}
			coderCtx := context.WithoutCancel(ctx)
			if !board.Reopened {
				// Its steps are its own task's, whichever task is next.
				coderCtx = context.WithValue(coderCtx, parallelBatchKey{}, []string{task.ID})
				m.rememberTestsAtStart(ctx, plan.ID, task.ID)
				m.rememberFilesAtStart(ctx, plan, task)
			}
			l := m.openLane(coderCtx, "Coder", task.ID, true, play)
			// Main does not wait while there is other work it can start.
			if more := m.canJoin(plan, board); !board.Reopened && len(more) > 0 {
				l.release(m.streamQueue)
				return agent.ToolResult{Content: "The Coder " + l.id + " is building task " + task.ID + ". Task " + strings.Join(more, ", ") + " can be built beside it: hand one over with delegate_task, or call wait_lane with \"" + l.id + "\". Its report comes to you when it is done.", About: []string{task.ID}}, nil
			}
			done, words := m.awaitLane(ctx, l, role.Steer)
			if done {
				// A failed Coder stops the turn with its reason.
				if result, err := l.finish(); err != nil {
					fatal = err
					return agent.ToolResult{}, err
				} else {
					return result, nil
				}
			}
			// The lane keeps working; its result comes back as a note when it
			// finishes, so the claim is released. A result that arrived while
			// Main was reading the owner's words goes out now.
			l.release(m.streamQueue)
			return agent.ToolResult{Content: laneWords(words) + "\nThe Coder " + l.id + " is still working. Answer them; pass a correction on with tell_coder, which stops nothing; or call wait_lane with \"" + l.id + "\" to wait for its report.", Owner: !strings.HasPrefix(words, agent.NotePrefix), About: m.lanes.aboutNote(words)}, nil
		}))
		if most := m.besideNowMost().most; most > 1 {
			// The batch is one lane: Main stays free while the Coders build,
			// and the owner's words reach Main while they work.
			together := orchestraTool("delegate_tasks", fmt.Sprintf("Hand over up to %d open tasks at once. Each gets its own Coder; their reports come to you together. Read each work, then check_task.\n- None needs another, and none shares a file with another.\n- Tell each which files the others hold.", most), []string{"handoffs", "model_id?"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
				var args struct {
					Handoffs []struct {
						ID           string `json:"task_id"`
						Instructions string
					}
					ModelID string `json:"model_id"`
				}
				if err := json.Unmarshal(raw, &args); err != nil {
					return agent.ToolResult{}, err
				}
				if m.coderLaneActive() {
					return agent.ToolResult{Content: coderBusy, IsError: true}, nil
				}
				if delegating {
					return agent.ToolResult{Content: "A handoff is already running.", IsError: true}, nil
				}
				board, err := m.evaluateSpec(ctx, m.readSpec())
				if err != nil {
					fatal = err
					return agent.ToolResult{}, err
				}
				plan := m.readSpec()
				var ids []string
				for _, h := range args.Handoffs {
					if strings.TrimSpace(h.Instructions) == "" {
						return agent.ToolResult{Content: "Give each task its instructions.", IsError: true}, nil
					}
					task, _ := plan.Task(h.ID)
					if why := m.failedWords(plan.ID, task, h.Instructions); why != "" {
						return agent.ToolResult{Content: "Task " + h.ID + ": " + why, IsError: true}, nil
					}
					ids = append(ids, h.ID)
				}
				if !work.Drive || !board.Pending {
					return agent.ToolResult{Content: "Hand off tasks only while the plan's work runs.", IsError: true}, nil
				}
				if why := sideBySide(plan, board, ids, m.besideNowMost()); why != "" {
					return agent.ToolResult{Content: "These tasks cannot be built at once: " + why + ". Hand over the current task " + board.NextID + " with delegate_task, or a set that fits.", IsError: true}, nil
				}
				coderID, err := coderFor(ctx, args.ModelID)
				if err == nil {
					err = mayBuild(ctx, coderID)
				}
				if err != nil {
					return agent.ToolResult{Content: err.Error(), IsError: true}, nil
				}
				delegating = true
				defer func() { delegating = false }()
				// Each task's files are noted before any Coder starts, so a
				// check that passes on what was already there proves nothing.
				for _, id := range ids {
					task, _ := plan.Task(id)
					m.rememberTestsAtStart(ctx, plan.ID, id)
					m.rememberFilesAtStart(ctx, plan, task)
				}
				// The batch outlives this call when the owner writes meanwhile.
				prefixes := make([]string, len(ids))
				for i := range ids {
					m.handOver(plan.ID, ids[i], args.Handoffs[i].Instructions)
					builders[ids[i]] = coderID
					handoffs++
					prefixes[i] = fmt.Sprintf("orchestra-%d-", handoffs)
				}
				batchCtx, stop := context.WithCancel(context.WithValue(context.WithoutCancel(ctx), parallelBatchKey{}, ids))
				l := m.openLane(batchCtx, "Coder", ids[0], true, func(ctx context.Context) (agent.ToolResult, error) {
					defer stop()
					lanes := make([]lane, len(ids))
					var wg sync.WaitGroup
					own, _ := ctx.Value(laneKey{}).(*bgLane)
					own.building(len(ids))
					for i, h := range args.Handoffs {
						task, _ := plan.Task(h.ID)
						beside := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return id == task.ID })
						emitRole("Coder", coderID, "start", "Task "+task.ID+": "+task.Name+" · beside "+strings.Join(beside, ", "))
						wg.Add(1)
						go func(i int, task spec.Task, instructions string) {
							defer wg.Done()
							defer own.builtOne()
							lanes[i] = runCoder(ctx, task, instructions, coderID, m.taskBrief(plan, board, task), prefixes[i], true)
							if lanes[i].err != nil {
								stop() // the owner's stop or no ends every Coder
							}
						}(i, task, h.Instructions)
					}
					wg.Wait()
					for _, l := range lanes {
						if l.said != "" && ctx.Err() == nil {
							emitRole("Coder", coderID, "error", "Task "+l.task.ID+": "+l.said)
						}
					}
					emitRole("Coder", coderID, "end", "")
					for _, l := range lanes {
						if l.err != nil {
							return agent.ToolResult{}, l.err
						}
					}
					var out []string
					isError := false
					for _, l := range lanes {
						isError = isError || l.result.IsError
						out = append(out, "Task "+l.task.ID+":\n"+l.result.Content)
					}
					return agent.ToolResult{Content: strings.Join(out, "\n\n"), IsError: isError}, nil
				})
				done, words := m.awaitLane(ctx, l, role.Steer)
				if done {
					if result, err := l.finish(); err != nil {
						fatal = err
						return agent.ToolResult{}, err
					} else {
						return result, nil
					}
				}
				// The lane keeps working; its result comes back as a note when
				// it finishes, so the claim is released. A result that arrived
				// while Main was reading the owner's words goes out now.
				l.release(m.streamQueue)
				return agent.ToolResult{Content: laneWords(words) + "\nThe Coder " + l.id + " is still working. Answer them; pass a correction on with tell_coder, which stops nothing; or call wait_lane with \"" + l.id + "\" to wait for its report.", Owner: !strings.HasPrefix(words, agent.NotePrefix), About: m.lanes.aboutNote(words)}, nil
			}).(agent.ToolFunc)
			// Each handoff is a task and its instructions.
			together.ToolSpec.Parameters.(map[string]any)["properties"].(map[string]any)["handoffs"] = map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
				"task_id":      map[string]string{"type": "string"},
				"instructions": map[string]string{"type": "string"},
			}, "required": []string{"task_id", "instructions"}}}
			mainTools = append(mainTools, together)
		}
		mainTools = append(mainTools,
			orchestraTool("check_task", "Run a task's check, once you have read the work and it is right. It passes: the task is built.", []string{"task_id"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
				var args struct {
					ID string `json:"task_id"`
				}
				if err := json.Unmarshal(raw, &args); err != nil {
					return agent.ToolResult{}, err
				}
				plan := m.readSpec()
				board, err := m.evaluateSpec(ctx, plan)
				if err != nil {
					fatal = err
					return agent.ToolResult{}, err
				}
				task, _ := plan.Task(args.ID)
				if slices.Contains(m.buildingNow(), args.ID) {
					return agent.ToolResult{Content: "Not run: a Coder is still at work on task " + args.ID + ".", IsError: true}, nil
				}
				if !slices.Contains(board.Ready, args.ID) {
					return agent.ToolResult{Content: "Not run: task " + args.ID + " is not open now. Open: " + cmp.Or(strings.Join(board.Ready, ", "), "none") + ".", IsError: true}, nil
				}
				if !board.Reopened {
					// Its check is its own task's, whichever task is next.
					ctx = context.WithValue(ctx, parallelBatchKey{}, []string{task.ID})
				}
				handoffs++
				prefix, failed := fmt.Sprintf("orchestra-%d-", handoffs), false
				said, ended, err := m.ownCheck(ctx, task.ID, role.Steer, func(ctx context.Context) (string, error) {
					result, err := checkTask(ctx, task, cmp.Or(builders[task.ID], m.coderModel), prefix)
					failed = result.IsError
					return result.Content, err
				})
				if err != nil {
					fatal = err
					return agent.ToolResult{Content: said}, err
				}
				if !ended {
					return agent.ToolResult{Content: "The check of task " + task.ID + " is running; its result comes to you."}, nil
				}
				return agent.ToolResult{Content: said, IsError: failed}, nil
			}),
			orchestraTool("tell_coder", "Say a word to a Coder at work. It reads it before its next step and goes on.", []string{"task_id", "message"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
				var args struct {
					Task    string `json:"task_id"`
					Message string
				}
				if err := json.Unmarshal(raw, &args); err != nil {
					return agent.ToolResult{}, err
				}
				told := false
				// One just handed its task may not be listening yet.
				for until := time.Now().Add(2 * time.Second); strings.TrimSpace(args.Message) != "" && ctx.Err() == nil; time.Sleep(stepWait) {
					told = m.lanes.tellCoder(args.Task, agent.NotePrefix+mainSays+args.Message)
					if told || time.Now().After(until) || !slices.Contains(m.buildingNow(), args.Task) {
						break
					}
				}
				if !told {
					return agent.ToolResult{Content: "Not passed on: give a message, and a task a Coder is at work on now: " + cmp.Or(strings.Join(m.lanes.hearing(), ", "), "none") + ".", IsError: true}, nil
				}
				return agent.ToolResult{Content: "The Coder of task " + args.Task + " reads it before its next step.", About: []string{args.Task}}, nil
			}),
			orchestraTool("pause_lane", "Pause a Coder after its current step. Its files stay.", []string{"lane"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
				var args struct{ Lane string }
				if err := json.Unmarshal(raw, &args); err != nil {
					return agent.ToolResult{}, err
				}
				l := m.laneByID(args.Lane)
				if l == nil {
					return agent.ToolResult{Content: noLane(args.Lane) + " Now at work: " + m.lanesNow() + ".", IsError: true}, nil
				}
				if l.label != "Coder" {
					return agent.ToolResult{Content: "Only a Coder can be paused. The " + l.label + " " + l.id + " goes on; stop_lane stops it.", IsError: true}, nil
				}
				l.pause()
				return agent.ToolResult{Content: "Paused " + l.id + " after its current step."}, nil
			}),
			orchestraTool("wait_lane", "Wait for work in the background, or for the owner to write.", []string{"lane"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
				var args struct{ Lane string }
				if err := json.Unmarshal(raw, &args); err != nil {
					return agent.ToolResult{}, err
				}
				l := m.laneByID(args.Lane)
				if l == nil {
					return agent.ToolResult{Content: noLane(args.Lane) + " Now at work: " + m.lanesNow() + ". One that ended has given its result above.", IsError: true}, nil
				}
				if l.resting() {
					return agent.ToolResult{Content: l.id + " is paused. Call resume_lane first.", IsError: true}, nil
				}
				l.claim()
				done, words := m.awaitLane(ctx, l, role.Steer)
				if !done {
					// The lane keeps working; its result comes back as a note
					// when it finishes, so the claim is released. A result
					// that arrived while Main was reading the owner's words
					// goes out now.
					l.release(m.streamQueue)
					return agent.ToolResult{Content: laneWords(words) + "\nThe " + l.label + " " + l.id + " is still at work" + map[bool]string{true: "; tell_coder passes a correction on to a Coder and stops nothing"}[l.label == "Coder"] + ".", Owner: !strings.HasPrefix(words, agent.NotePrefix), About: m.lanes.aboutNote(words)}, nil
				}
				result, err := l.finish()
				if err != nil && l.halted() {
					result.Content = strings.TrimSpace(l.id + " was stopped.\n" + result.Content)
					return result, nil
				}
				fatal = err
				return result, err
			}),
			orchestraTool("resume_lane", "Resume a paused background lane from its next step.", []string{"lane"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
				var args struct{ Lane string }
				if err := json.Unmarshal(raw, &args); err != nil {
					return agent.ToolResult{}, err
				}
				l := m.laneByID(args.Lane)
				if l == nil {
					return agent.ToolResult{Content: noLane(args.Lane) + " Now at work: " + m.lanesNow() + ".", IsError: true}, nil
				}
				if why := m.mendWaits(); l.label == "Coder" && len(l.tasks) == 0 && why != "" {
					return agent.ToolResult{Content: why, IsError: true}, nil
				}
				l.resume()
				return agent.ToolResult{Content: "Resumed " + l.id + "."}, nil
			}),
			m.stopLaneTool(),
		)
		// The handoff itself has no file effects. Its nested writes and check
		// each enter the original tool guard under the same project lock.
		began := time.Now()
		work.BeforeTool = func(ctx context.Context, call provider.ToolCall) error {
			if m.checkLaneActive() {
				if err := checkGate(ctx, m, call); err != nil {
					return err
				}
			}
			if call.Name == "wait_lane" || call.Name == "check_task" {
				fatal = nil
			}
			if call.Name == "delegate_task" || call.Name == "delegate_tasks" {
				fatal = nil
				if err := m.dataHeld(ctx, m.readSpec(), false); err != nil {
					return err
				}
				return m.heldForCause(work.Tools, m.readSpec(), call, "", began)
			}
			if err := m.oneWriter(ctx, call); err != nil {
				return err
			}
			if m.besideCommand(ctx, call) {
				// Its lane judges it, from its start to its end.
				fatal = nil
				return nil
			}
			return role.BeforeTool(ctx, call)
		}
		work.AfterTool = func(ctx context.Context, call provider.ToolCall, result *agent.ToolResult) error {
			if call.Name == "delegate_task" || call.Name == "delegate_tasks" || m.besideCommand(ctx, call) {
				return fatal
			}
			if (call.Name == "wait_lane" || call.Name == "check_task") && fatal != nil {
				return fatal
			}
			return role.AfterTool(ctx, call, result)
		}
	}
	if work.PlanID == "" && len(m.judgeModels) > 0 && m.reviewTools != nil {
		mainTools = append(mainTools, m.stopLaneTool())
	}
	// In chat, handing off a task is asking for the plan's work: the same step
	// as start_work, which opens the plan card when the plan still waits.
	if start := slices.IndexFunc(mainTools, func(t agent.Tool) bool { return t.Spec().Name == "start_work" }); start >= 0 && work.PlanID == "" {
		begin := mainTools[start]
		mainTools = append(mainTools, orchestraTool("delegate_task", "From chat this only starts or continues the plan's work, as start_work does.", []string{"task_id", "instructions", "model_id?"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct {
				ID           string `json:"task_id"`
				Instructions string
			}
			plan, unread := m.readSpec(), json.Unmarshal(raw, &args)
			ask := json.RawMessage("{}")
			if _, known := plan.Task(args.ID); known {
				ask = json.RawMessage(`{"open_plan":true}`) // one of its tasks is named
			}
			waiting := m.ownWaits()
			result, err := begin.Call(ctx, ask)
			if err == nil && !result.IsError {
				if _, known := plan.Task(args.ID); unread == nil && known && !waiting && strings.TrimSpace(args.Instructions) != "" {
					if m.keptWords == nil {
						m.keptWords = map[string]string{}
					}
					m.keptWords[plan.ID+"/"+args.ID] = args.Instructions
					result.Content += " These instructions are kept, and nothing in them ran yet: once the work runs, delegate_task for task " + args.ID + " without instructions sends them."
					return result, nil
				}
				result.Content += " These instructions were not passed on and nothing in them ran: hand the task over again once the work runs."
			}
			return result, err
		}))
	}
	// Main's long command is a lane, so the owner's words reach him meanwhile.
	// The request passes unchanged. A proof runs inline; one the owner sent to
	// the background returns at once.
	tool := registry0(mainTools, "run_command")
	if tool == nil && m.coderModel != "" && work.Tools != nil {
		tool = work.Tools.Lookup("run_command")
	}
	if tool != nil && m.project != nil {
		mainTools = slices.DeleteFunc(mainTools, func(t agent.Tool) bool { return t.Spec().Name == "run_command" })
		mainTools = append(mainTools, agent.ToolFunc{
			ToolSpec: tool.Spec(),
			Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
				var args struct {
					Background bool
					Timeout    int `json:"timeout_seconds"`
				}
				if err := json.Unmarshal(raw, &args); err != nil {
					return agent.ToolResult{}, err
				}
				// A proof-marked command, the owner's own, or one that goes to
				// the background runs inline: only a command in the turn is a
				// lane, one with its own time limit included.
				if markedForCheck(ctx) || tools.IsOwnerCommand(ctx) || args.Background && mainCommand == nil {
					return tool.Call(ctx, raw)
				}
				if len(commandsFromArgs(raw)) == 0 {
					return tool.Call(ctx, raw)
				}
				play := m.noteRun(func(ctx context.Context) (agent.ToolResult, error) { return tool.Call(ctx, raw) })
				var most []time.Duration
				if mainCommand != nil {
					play = m.noteRun(mainCommand(raw))
					if m.coderLaneActive() {
						// Beside a Coder, a long one goes on by itself.
						most = append(most, besideWait)
					}
				}
				l := m.openLane(context.WithoutCancel(ctx), "Command", "", true, play)
				l.mu.Lock()
				l.open = mainCommand != nil && args.Timeout <= 0
				l.mu.Unlock()
				done, words := m.awaitLane(ctx, l, role.Steer, most...)
				if done {
					result, err := l.finish()
					if mainCommand != nil {
						fatal = err
					}
					return result, err
				}
				l.release(m.streamQueue)
				if words == "" {
					return agent.ToolResult{Content: "The command " + l.id + " is still running beside the Coder; its result comes to you when it ends. Go on, or call wait_lane with \"" + l.id + "\".", About: []string{provider.AboutAll}}, nil
				}
				return agent.ToolResult{Content: laneWords(words) + "\nThe command " + l.id + " is still running." + answerNow(work, l.id, "result"), Owner: !strings.HasPrefix(words, agent.NotePrefix), About: m.lanes.aboutNote(words)}, nil
			},
		})
	}
	registry, err := agent.NewToolRegistry(mainTools...)
	if err != nil {
		return agent.Turn{}, err
	}
	work.Tools = registry
	work.Closed = m.closedTools(work)
	if len(m.judgeModels) > 0 && m.reviewTools != nil {
		ctx = context.WithValue(ctx, wholeReviewKey{}, func(ctx context.Context, what, body string) agent.Reading {
			talk := m.roundsText(what, body)
			question := wholeReview(what, body, ownerWords(history, said.Load().(string)))
			if talk != "" {
				// The same form each round; only the open point goes with it.
				if path, err := m.spillArtifact(body); err == nil {
					body = "It is in " + path + ". Open it where you need it."
				}
				question = wholeReview(what, body+talk, lastWords(history, said.Load().(string)))
				question = question[:strings.LastIndex(question, askedLine)+len(askedLine)] + stillUnsettled
			} else if before := m.approvedBefore(what); before != "" {
				question += onlyChanged(what, before, body)
			}
			ids := slices.Clone(m.judgeModels)
			if missing, _ := ctx.Value(missingKey{}).([]string); len(missing) > 0 {
				ids = missing
			}
			return m.consult(ctx, &role, "Advisor", ids, question, fmt.Sprintf("whole-%d-", consultations.Add(1)), what == finishedWork || what == repairedWork, m.lacksOnFinished(what), emitRole)
		})
		ctx = context.WithValue(ctx, authorKey{}, func(ctx context.Context, author, question string) agent.Reading {
			return m.consult(ctx, &role, "Advisor", []string{author}, question, fmt.Sprintf("test-%d-", consultations.Add(1)), true, lacksAnswer, emitRole)
		})
	}
	// Main's words do not end the turn while its work runs, and no check looks
	// at files a Coder is still changing: the owner's next words or the next
	// result continue it.
	if ready := work.Ready; ready != nil {
		work.Ready = func(ctx context.Context) (string, bool, error) {
			if m.nextNews(ctx, work.Steer) {
				return "", true, nil
			}
			if err := ctx.Err(); err != nil {
				return "", false, err
			}
			return ready(ctx)
		}
	}
	turn, err := work.RunTurn(ctx, history, text)
	// A turn a step ended, to start the work or open a project, has no words:
	// the next turn takes over.
	for err == nil && turn.AssistantText != "" && m.nextNews(ctx, work.Steer) {
		select {
		case text = <-work.Steer:
			work.OnSteer(text)
		default:
			continue // the owner took it back
		}
		work.Images = nil
		calls := turn.ToolCalls
		turn, err = work.RunTurn(ctx, turn.Messages, text)
		turn.ToolCalls += calls
	}
	m.endOwnChecks()
	if err == nil {
		err = ctx.Err()
	}
	if cause := context.Cause(ctx); err != nil && cause != nil {
		err = cause
	}
	if err != nil || m.headless {
		// Nobody is there to read what still runs after an unattended run.
		m.endLanes()
	}
	return turn, err
}

// repairWay keeps a repair to its own lines, for whoever builds.
const repairWay = "\n- A repair changes only the lines at fault, never the whole file. What works stays as it is."

// workWords are Main's ways out of a task, the same through the whole work.
func (m *model) workWords() string {
	done := "Built, or already done"
	if m.coderModel != "" {
		done = "Already done"
	}
	return "\n\nIn the work\n- " + done + ": say so, and the check runs.\n- What breaks the owner's words is repaired or brought to them, never left in a note. The test that showed it stays.\n" + wrongPlan + m.wrongDesign() +
		"- A short choice for the owner: ask_owner. Anything else only they can decide, two of their wishes that cannot both hold included: begin your reply with NEEDS_OWNER: and the question."
}

const coderBusy = "A Coder is already working in this project. Wait for its report, or pause or stop it first."

// advisorsRule is when the owner's advisors are asked: about the whole, at the
// start and at the end, and in between only when the work needs them.
const advisorsRule = "\n- Advisors read the study, the design, the plan and the finished work by themselves." +
	"\n- You lead that talk: answer what they ask. One round, three at most; then you close it and decide. Closed stays closed, unless a new fact comes." +
	"\n- Stuck, or a hard task ahead: consult_specialist, role=advisors. Not to check again what passed."

// conductsCoder is Main's part while the Coder builds: whoever writes sees
// its own lines, and Main the whole.
const conductsCoder = "\n- The Coder sees its task; you hold the whole: the owner's words, the study, the plan, what the advisors said. Read what comes back against it, also when its check passed." +
	"\n- Missed or failed: find why, then tell it where, what is wrong and the way."

// wholeReviewKey carries the advisors' whole review to the tools that put a
// study, a design or a plan before the owner.
type wholeReviewKey struct{}

type ownerSpokeKey struct{}

// ownerSpoke is what the owner wrote in this chat, the open turn included.
type ownerSpoke struct {
	mu sync.Mutex
	// said is each message as its sentences, the words alone.
	said [][]string
}

func (o *ownerSpoke) add(text string) {
	if strings.HasPrefix(text, agent.NotePrefix) {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	var sentences []string
	for _, one := range sentenceEnd.Split(goesOn.ReplaceAllString(text, " "), -1) {
		if one = wordsOnly(one); one != "" {
			sentences = append(sentences, one)
		}
	}
	o.said = append(o.said, sentences)
}

// A new line alone ends no sentence: "do not" can stand on the line before.
var (
	sentenceEnd = regexp.MustCompile(`[.!?؟]+(\s|$)|[。！？]|\n\s*\n`)
	goesOn      = regexp.MustCompile(`(?i)\.{2,}|:\s*\n|\b(?:e\.g|i\.e|etc|vs)\.`)
)

// ownerWrote says whether the owner wrote this in this chat: one whole sentence
// or several that follow each other. A part could leave out their "not".
func ownerWrote(ctx context.Context, quote string) bool {
	o, _ := ctx.Value(ownerSpokeKey{}).(*ownerSpoke)
	quote = wordsOnly(quote)
	if o == nil || quote == "" {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, sentences := range o.said {
		for i := range sentences {
			rest := quote
			for _, one := range sentences[i:] {
				after, found := strings.CutPrefix(rest, one)
				if !found {
					break
				}
				if after == "" {
					return true
				}
				rest = strings.TrimPrefix(after, " ")
			}
		}
	}
	return false
}

// adviseOnce gives a whole piece to the advisors once before the owner sees
// it. It returns what they said, or "" when there are none, they already read
// this kind of piece since the last approved plan, or none of them could read
// it: then it does not count as read, and the owner's card says so.
func (m *model) adviseOnce(ctx context.Context, what, body string) string {
	ask, ok := ctx.Value(wholeReviewKey{}).(func(context.Context, string, string) agent.Reading)
	if !ok {
		m.noteUnread(m.beginPath("unread."+what), nil)
		return ""
	}
	if m.advised(what) {
		return ""
	}
	reading := ask(ctx, what, body)
	if ctx.Err() != nil && !goesWithout(ctx) || m.setApart(ctx) {
		return ""
	}
	m.noteUnread(m.beginPath("unread."+what), reading.Unread)
	if reading.Read == 0 {
		return ""
	}
	m.markAdvised(what)
	if err := m.keepRounds(what, append(m.rounds(what), advisorRound{Said: reading.Said, Read: body})); err != nil {
		logEvent("advisors", "what they said could not be kept", err)
	}
	return reading.Said
}

// weighAdvice is what Main does with what the advisors say.
const weighAdvice = "- What they say is advice: check it, and you decide." +
	"\n- What they ask, you answer, from the files, the chat and the owner's words."

// roundsMost is how often the advisors speak about one piece before Main
// closes the talk.
const roundsMost = 3

// advisorRound is what the advisors read of a piece and said of it, and Main's
// answer.
type advisorRound struct{ Read, Said, Answer string }

// pieceKey carries the piece advisors read in the background. Meanwhile it can
// be cancelled, or become the work at hand: where its text is kept says so.
type pieceKey struct{}

type readPiece struct{ what, body string }

// setApart is whether that piece was dropped or sent anew while it was read.
func (m *model) setApart(ctx context.Context) bool {
	piece, ok := ctx.Value(pieceKey{}).(readPiece)
	return ok && m.beginText("read."+piece.what) != piece.body
}

// advisorsOn names the background reading of a piece.
func advisorsOn(what string) string { return "Advisors on the " + what }

func (m *model) rounds(what string) (all []advisorRound) {
	_ = json.Unmarshal([]byte(m.beginText("rounds."+what)), &all)
	return all
}

func (m *model) keepRounds(what string, all []advisorRound) error {
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return writeState(m.beginPath("rounds."+what), data, false)
}

// answered keeps Main's answer to the advisors and has them read again, while
// a round is left.
func (m *model) answered(what, answer string) error {
	all := m.rounds(what)
	if strings.TrimSpace(answer) == "" || len(all) == 0 || len(all) >= roundsMost || !m.advised(what) {
		return nil
	}
	all[len(all)-1].Answer = strings.TrimSpace(answer)
	if err := m.keepRounds(what, all); err != nil {
		return err
	}
	m.readAgain(what)
	return nil
}

// stillUnsettled is what every round after the first asks.
const stillUnsettled = "What is still not settled?" +
	"\n- Main's answer and what Main changed: do they hold?" +
	"\n- What is settled stays settled, unless you have a new fact. Nothing left: say so in one line."

// roundsText is what the advisors' next round is about: what Main settled
// before, what they said last, Main's answer to it, and what changed since.
func (m *model) roundsText(what, now string) string {
	all := m.rounds(what)
	if len(all) == 0 || all[len(all)-1].Answer == "" {
		return ""
	}
	last := all[len(all)-1]
	var b strings.Builder
	for i, round := range all[:len(all)-1] {
		fmt.Fprintf(&b, "\n\nSettled in round %d, by Main:\n%s", i+1, round.Answer)
	}
	fmt.Fprintf(&b, "\n\nRound %d, the advisors:\n%s\n\nMain:\n%s\n\nChanged since you read it\n%s", len(all), last.Said, last.Answer, changedLines(last.Read, now))
	return b.String()
}

// taskPoint says where the work is, and what its check showed when it failed.
func (m *model) taskPoint(plan spec.Spec, id string) string {
	task, ok := plan.Task(id)
	if !ok {
		return ""
	}
	at := "\n\nThe work is at task " + task.ID + ": " + task.Name
	if _, why := m.lastFailure(plan.ID, task); why != "" {
		at += "\nIts check did not pass: " + tail(why, 2<<10)
	}
	return at
}

// lastWords are the owner's newest words alone.
func lastWords(history []provider.Message, text string) string {
	for i := len(history) - 1; i >= 0 && (strings.HasPrefix(text, agent.NotePrefix) || strings.TrimSpace(text) == ""); i-- {
		if history[i].Role == "user" && !history[i].Note {
			text = history[i].Content
		}
	}
	return ownerWords(nil, text)
}

// roundsLeft tells Main whether the talk can go on.
func (m *model) roundsLeft(what string) string {
	left := roundsMost - len(m.rounds(what))
	if left <= 0 {
		return "\n- That was the last round."
	}
	return fmt.Sprintf("\n- Only when a point that changes the work is open, and neither the files nor you can settle it: one more round (%d left), with your word to them in \"answer\".", left)
}

// readingOf is what a reading already asked for says: asked again before it
// ended, this call waits for it, so nothing spins or is paid for twice. The
// owner's words come first even then.
func (m *model) readingOf(ctx context.Context, l *bgLane, steer <-chan string, still string) agent.ToolResult {
	l.claim()
	if done, words := m.awaitLane(ctx, l, steer); !done {
		l.release(m.streamQueue)
		if words == "" {
			return agent.ToolResult{Content: "The reading was stopped.", IsError: true}
		}
		return agent.ToolResult{Content: laneWords(words) + "\n" + still, NotRun: true, Owner: !strings.HasPrefix(words, agent.NotePrefix), About: m.lanes.aboutNote(words)}
	}
	result, err := l.finish()
	m.lanes.drop(l.id)
	if err != nil {
		return agent.ToolResult{Content: err.Error(), IsError: true}
	}
	return result
}

// stopLaneTool lets Main end what runs in the background.
func (m *model) stopLaneTool() agent.Tool {
	return orchestraTool("stop_lane", "Stop a background lane now. Its command tree is cancelled; a task is not proven. Advisors on a piece: it goes on without those who have not answered.", []string{"lane"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		var args struct{ Lane string }
		if err := json.Unmarshal(raw, &args); err != nil {
			return agent.ToolResult{}, err
		}
		l := m.laneByID(args.Lane)
		if l == nil {
			return agent.ToolResult{Content: noLane(args.Lane) + " Now at work: " + m.lanesNow() + ".", IsError: true}, nil
		}
		proven := " The task is not proven."
		if strings.HasPrefix(l.label, advisorsOn("")) {
			proven = ""
		}
		l.claim()
		l.byMain.Store(true)
		l.stop()
		if !l.ends(stopWait) {
			l.release(m.streamQueue)
			return agent.ToolResult{Content: "Stopping " + l.id + "; its last step is still ending." + proven}, nil
		}
		result, _ := l.finish()
		return agent.ToolResult{Content: strings.TrimSpace("Stopped " + l.id + "." + proven + "\n" + result.Content)}, nil
	})
}

// goesWithout reports a reading Main ended: what was said until then counts,
// and the rest have not read it.
func goesWithout(ctx context.Context) bool {
	l, _ := ctx.Value(laneKey{}).(*bgLane)
	return l != nil && l.byMain.Load()
}

// advisorsFirst has the advisors read a whole piece once before the owner sees
// it, in the background: Main stays free for the owner meanwhile. It reports
// whether the piece still waits for them. answer is Main's word to what they
// said before; then is how Main closes it.
func (m *model) advisorsFirst(ctx context.Context, what, body, answer, then string) (agent.ToolResult, bool) {
	const notYet = "Not shown to the owner yet"
	label := advisorsOn(what)
	for _, l := range m.lanesActive() {
		if l.label != label {
			continue
		}
		return m.readingOf(ctx, l, m.steer, notYet+": the advisors are still reading it."), true
	}
	ctx = context.WithValue(ctx, pieceKey{}, readPiece{what, strings.TrimSpace(body)})
	if m.advised(what + "-unread") {
		// None of them could read it: the owner's card says so.
		m.forgetAdvised(what + "-unread")
		return agent.ToolResult{}, false
	}
	_, ask := ctx.Value(wholeReviewKey{}).(func(context.Context, string, string) agent.Reading)
	if !ask {
		m.adviseOnce(ctx, what, body) // notes that nobody read it
		return agent.ToolResult{}, false
	}
	if err := m.answered(what, answer); err != nil {
		return agent.ToolResult{Content: "Your answer to the advisors was not kept: " + err.Error(), IsError: true}, true
	}
	if m.advised(what) && (what != "design" || !m.viewsDue()) {
		return agent.ToolResult{}, false
	}
	if err := writeState(m.beginPath("read."+what), []byte(body), false); err != nil {
		return agent.ToolResult{Content: "What the advisors are to read could not be kept: " + err.Error(), IsError: true}, true
	}
	l := m.openLane(context.WithoutCancel(ctx), label, "", false, func(ctx context.Context) (agent.ToolResult, error) {
		read := ""
		if what == "design" {
			read = m.ownViews(ctx)
		}
		said := m.adviseOnce(ctx, what, body)
		if m.setApart(ctx) {
			return agent.ToolResult{Content: "The " + what + " the advisors were reading was set aside meanwhile. Nothing of it goes on.", NotRun: true}, nil
		}
		if said == "" && ctx.Err() != nil && !goesWithout(ctx) {
			return agent.ToolResult{Content: notYet + ": the reading was stopped before its end, so the advisors have said nothing about the " + what + ". Sent again as_read, they read it.", NotRun: true}, nil
		}
		if read += said; read == "" {
			m.markAdvised(what + "-unread")
			return agent.ToolResult{Content: notYet + ": no advisor could read the " + what + ". Sent again, its card opens and says so."}, nil
		}
		return agent.ToolResult{Content: notYet + ". From your advisors, to you alone:\n" + read + "\n\n" + weighAdvice + "\n" + then + m.roundsLeft(what), NotRun: true}, nil
	})
	return agent.ToolResult{Content: notYet + ": their advisors are reading it (" + l.id + "). What they say comes to you. Nothing is needed from the owner for that: end your reply without NEEDS_OWNER.", NotRun: true}, true
}

// noteUnread keeps who could not read a piece, and why, beside it.
func (m *model) noteUnread(path string, unread []string) {
	if len(unread) == 0 {
		_ = os.Remove(path)
	} else if err := writeState(path, []byte(strings.Join(unread, "\n")), false); err != nil {
		logEvent("advisors", "cannot keep who did not read it", err)
	}
}

// ownView names their own answer, asked for before the design is shown.
const ownView = "approved study"

const noneShown = "No design is shown: this is your own."

// finishedWork names the advisors' last reading, of what was built.
const finishedWork = "finished work"

// repairedWork is their reading after a repair: only what it changed.
const repairedWork = "repair"

func (m *model) advised(what string) bool {
	return slices.Contains(strings.Fields(m.beginText("advised")), what)
}

// advisedMu: Main and the advisors beside it both write the one note.
var advisedMu sync.Mutex

func (m *model) markAdvised(what string) {
	advisedMu.Lock()
	defer advisedMu.Unlock()
	_ = writeState(m.beginPath("advised"), []byte(m.beginText("advised")+"\n"+what), false)
}

// forgetAdvised lets the advisors be asked about this again, in a new talk.
func (m *model) forgetAdvised(what string) {
	_ = removeState(m.beginPath("rounds."+what), m.beginPath("noted."+what))
	m.readAgain(what)
}

// readAgain has the advisors read this once more, in the same talk.
func (m *model) readAgain(what string) {
	advisedMu.Lock()
	defer advisedMu.Unlock()
	kept := strings.Fields(m.beginText("advised"))
	if left := slices.DeleteFunc(slices.Clone(kept), func(s string) bool { return s == what }); len(left) < len(kept) {
		_ = writeState(m.beginPath("advised"), []byte(strings.Join(left, "\n")), false)
	}
}

// askedLine stands before the question itself, after its background.
const askedLine = "The question to answer:\n"

// lacksOnFinished holds a reading of the finished work to its tests.
func (m *model) lacksOnFinished(what string) func(string) error {
	if what == repairedWork && m.mustTry {
		return func(reply string) error { return lacksTests(reply, nil) }
	}
	if what != finishedWork || !m.mustTry {
		return nil
	}
	required := m.requirements()
	return func(reply string) error { return lacksTests(reply, required) }
}

// wholeOf heads the piece itself in the question.
func wholeOf(what string) string { return "The whole " + what + ":" }

// wholeReview asks for a reading of the whole piece, not of one step.
func wholeReview(what, body, words string) string {
	question := "What the owner wrote. Read it for what they mean:\n" + words + "\n\n" + wholeOf(what) + "\n" + body + "\n\n" + askedLine
	switch what {
	case ownView:
		return question + "What would you do, and how would you know it is right? " + noneShown +
			"\n- The way you would choose, the strongest other one, and what would show you are wrong." +
			"\n- Then up to three lines OPEN: what must be true of any right result, each with a line TEST: how to see it fail."
	case "study":
		return question + "Is this what the owner means, and who and what will use it?" +
			"\n- What holds, and what does not: wrong, old or without a source." +
			"\n- What was not looked at, or exists already." +
			"\n- What must be asked of the owner before a design."
	case "design":
		return question + "Does it work for everyone and everything it serves?" +
			"\n- Which decision rests on something not shown." +
			"\n- Which path, state, failure or person is missing." +
			"\n- What it changes for those who rely on it today." +
			"\n- Whether the owner can see it running."
	case "plan":
		return question + "Does it give the owner all they asked for?" +
			"\n- What is missing against the request, the study and the design." +
			"\n- An exception to a clear rule of theirs that they did not give." +
			"\n- For each task: do its files cover its scope and its check? Can the check pass from the project's root with only the earlier tasks done?" +
			"\n- For each task: a wrong or half-done result its check would still pass, and the check that catches it." +
			"\n- What must never happen or be shown: is it looked for everywhere it could end up, what ships included?"
	case repairedWork:
		return question + "Is the repair right, and does what it touches still work?" +
			"\n- You read the finished work before. Judge only what changed since, and what that touches." +
			"\n- One line OPEN: for each thing no test above covers, with its requirement's number. None: NOTHING OPEN." +
			"\n- Under each, one line TEST: a command. It fails while that is wrong, passes when it is right, runs from the project's root and leaves the files as they are."
	}
	return question + "Does the finished work do what the owner's words, the study, the design and the plan ask? Its checks passed." +
		"\n- Read the files: quote the plan's words beside what the file has." +
		"\n- One line OPEN: for each requirement, with its number and whether it is met, and for each other thing you found." +
		"\n- Under each, one line TEST: a command. It fails while that is wrong, passes when it is right, runs from the project's root and leaves the files as they are." +
		"\n- Also the inputs, files and states the request allows and this project does not hold now." +
		"\n- Last, without OPEN:, what someone using it first should know."
}

// approvedBefore is the study, design or plan the owner approved, which the one
// now sent corrects. "" is a first one.
func (m *model) approvedBefore(what string) string {
	switch {
	case what == "study" || what == "design":
		return m.beginText(what + ".md")
	case what == "plan":
		return m.openText()
	}
	return ""
}

// onlyChanged keeps the reading of a corrected piece to what is new in it.
func onlyChanged(what, before, now string) string {
	return "\n- The owner approved this " + what + " before. Judge only what changed, and what it touches.\n" + changedLines(before, now)
}

func changedLines(before, now string) string {
	lines := func(text, other string) string {
		had := strings.Split(other, "\n")
		return strings.Join(slices.DeleteFunc(strings.Split(text, "\n"), func(line string) bool {
			return strings.TrimSpace(line) == "" || slices.Contains(had, line)
		}), "\n")
	}
	return "Taken out:\n" + cmp.Or(lines(before, now), "nothing") + "\nPut in:\n" + cmp.Or(lines(now, before), "nothing")
}

// ownerWords are the owner's own messages so far. The newest is whole; an older
// one over 4 KB keeps its two ends, and what does not fit is said.
func ownerWords(history []provider.Message, text string) string {
	words := []string{}
	if !strings.HasPrefix(text, agent.NotePrefix) && strings.TrimSpace(text) != "" {
		words = append(words, text)
	}
	room := 16<<10 - len(text)
	for i := len(history) - 1; i >= 0; i-- {
		message := history[i]
		if message.Role != "user" || message.Note || strings.TrimSpace(message.Content) == "" {
			continue
		}
		if room <= 0 {
			words = append(words, "(What they wrote before this is not here; it did not fit.)")
			break
		}
		said := message.Content
		if len(said) > 4<<10 {
			said = strings.ToValidUTF8(said[:2<<10], "") + " … " + strings.ToValidUTF8(said[len(said)-2<<10:], "")
		}
		room -= len(said)
		words = append(words, said)
	}
	if len(words) == 0 {
		return "- Nothing in this chat. The approved plan holds what they asked."
	}
	slices.Reverse(words)
	return "- " + strings.Join(words, "\n- ")
}

func noLane(name string) string {
	if strings.TrimSpace(name) == "" {
		return "Name the lane."
	}
	return "No such lane now: " + name + "."
}

// advisorTalk is what an advisor read and said in one chat, and the files as
// they were then.
type advisorTalk struct {
	Files    map[string]string
	Messages []provider.Message
}

// changedNamed is how many changed files an advisor hears by name.
const changedNamed = 60

var advisorTalksMu sync.Mutex

func advisorTalksPath(chat string) string { return strings.TrimSuffix(chat, ".json") + ".advisors" }

// talkedBefore is what an advisor (its role and model) read and said in this
// chat so far. It is kept beside the chat, so it lasts when the window closes.
func (m *model) talkedBefore(chat, who string) advisorTalk {
	advisorTalksMu.Lock()
	defer advisorTalksMu.Unlock()
	return m.chatTalks(chat)[who]
}

// chatTalks needs advisorTalksMu.
func (m *model) chatTalks(chat string) map[string]advisorTalk {
	if m.advisorTalks == nil {
		m.advisorTalks = map[string]map[string]advisorTalk{}
	}
	talks, known := m.advisorTalks[chat]
	if !known {
		talks = map[string]advisorTalk{}
		if chat != "" {
			if data, err := os.ReadFile(advisorTalksPath(chat)); err == nil {
				if err := json.Unmarshal(data, &talks); err != nil {
					logEvent("advisors", "their talk could not be read", err)
				}
			}
		}
		m.advisorTalks[chat] = talks
	}
	return talks
}

// newChatTalks sets what the advisors know in a chat not saved yet: nothing, or
// what they knew in the chat it is a copy of.
func (m *model) newChatTalks(copied string) {
	advisorTalksMu.Lock()
	defer advisorTalksMu.Unlock()
	talks := m.chatTalks("")
	clear(talks)
	if copied != "" {
		maps.Copy(talks, m.chatTalks(copied))
	}
}

// savedChatTalks gives a chat's talks their place once the chat has one.
func (m *model) savedChatTalks(chat string) {
	advisorTalksMu.Lock()
	defer advisorTalksMu.Unlock()
	talks := m.advisorTalks[""]
	delete(m.advisorTalks, "")
	if len(talks) > 0 {
		m.advisorTalks[chat] = talks
		m.writeTalks(chat, talks)
	}
}

// keepTalked keeps an advisor's talk after a question. before is how many
// messages it began with: when another question was answered meanwhile, both
// stay.
func (m *model) keepTalked(chat, who, question string, before int, talk advisorTalk) {
	advisorTalksMu.Lock()
	defer advisorTalksMu.Unlock()
	talks := m.chatTalks(chat)
	if now := talks[who]; len(now.Messages) != before {
		from := slices.IndexFunc(talk.Messages, func(one provider.Message) bool { return one.Role == "user" && strings.HasSuffix(one.Content, question) })
		if from < 0 {
			return
		}
		same := maps.Clone(now.Files) // what differs between the two counts as changed
		maps.DeleteFunc(same, func(name, sum string) bool { return talk.Files[name] != sum })
		talk = advisorTalk{same, append(slices.Clone(now.Messages), talk.Messages[from:]...)}
	}
	for i := range talk.Messages {
		if talk.Messages[i].Role != "assistant" {
			talk.Messages[i].Content = m.project.Hide(talk.Messages[i].Content)
		}
	}
	talks[who] = talk
	m.writeTalks(chat, talks)
}

func (m *model) writeTalks(chat string, talks map[string]advisorTalk) {
	if chat == "" || m.stateDir == "" {
		return
	}
	data, err := json.Marshal(talks)
	if err == nil {
		err = writeState(advisorTalksPath(chat), data, false)
	}
	if err != nil {
		logEvent("advisors", "their talk was not kept", err)
	}
}

// readerRole searches the project for Main and brings back places, not views.
const readerRole = "Reader"

// consult asks the named models at once, each read-only and on its own, and
// returns every answer, a failed one included. Each goes on from what it read
// and said before and hears which files changed since. With mustOpen it opens
// the files itself.
func (m *model) consult(ctx context.Context, main *agent.Agent, label string, ids []string, question, prefix string, mustOpen bool, lacks func(string) error, emitRole func(role, model, kind, text string)) agent.Reading {
	team := agent.Team{MustOpen: mustOpen, Validate: lacks, OnJudgeEvent: func(event agent.JudgeEvent) {
		emitRole(label, event.Model, event.Kind, event.Text)
	}}
	reads := withoutTools(m.reviewTools, "ask_owner", "ask_secret", "shell_output", "use_skill")
	if m.reviewTools.Lookup("use_skill") != nil {
		reads = withTool(m.skillsFor(false), reads)
	}
	right := "\n- If it is right, say so in one line, and what that rests on."
	if lacks != nil || strings.HasPrefix(prefix, "test-") || strings.Contains(question, noneShown) {
		right = "" // these are answered in the form the question asks for
	}
	inherited := main.Instructions
	alone := strings.Contains(question, wholeOf(ownView))
	if alone || strings.Contains(question, wholeOf("design")) {
		inherited = strings.Replace(inherited, m.beginPart("design"), "", 1)
		if text, _, _, open := m.openPlan(); alone && open {
			inherited = strings.Replace(inherited, lockedNote(text), "", 1)
		}
	}
	var files map[string]string
	if m.project != nil {
		files, _ = m.project.FileSums(ctx)
	}
	chat, before := m.sessionPath, map[string]advisorTalk{}
	who := func(id string) string { return label + "\x00" + id }
	for _, id := range ids {
		before[id] = m.talkedBefore(chat, who(id))
	}
	team.Earlier = func(id string) []provider.Message { return before[id].Messages }
	if files != nil {
		team.Keep = func(id string, messages []provider.Message) {
			m.keepTalked(cmp.Or(chat, m.sessionPath), who(id), question, len(before[id].Messages), advisorTalk{files, messages})
		}
	}
	given := ""
	if !mustOpen {
		given = "\n- Files that come with the question need no opening."
	}
	team.Enclose = func(ctx context.Context, id string) string {
		text, changed := "", []string(nil)
		if talk := before[id]; len(talk.Messages) > 0 {
			text = "Your earlier readings and answers are above. Hold to them; where one changes, name the new fact.\n"
			if changed = tools.ChangedFiles(talk.Files, files); len(changed) > 0 {
				named, more := changed, ""
				if len(changed) > changedNamed {
					named, more = changed[:changedNamed], fmt.Sprintf(" and %d more", len(changed)-changedNamed)
				}
				text += "Changed since you read them: " + strings.Join(named, ", ") + more + ".\n"
			} else {
				text += "No project file changed since.\n"
			}
			text += "\n"
		}
		if mustOpen {
			return text
		}
		return text + m.filesFor(agent.ForModel(ctx, m.orchestraBudget(id)), reads, question, files, before[id].Messages, changed)
	}
	duty := "- You advise Mr. Code's Main (" + label + "). You read, and change nothing. A closed file stays closed: name it and go on." +
		"\n- You write no file and run no command. What should be changed, run or tried, you say in your answer."
	way := "\n\nHow you advise" +
		"\n- Answer the question at the end: what you see, what you would do, why." +
		"\n- Name files and facts. No status report." +
		given +
		"\n- What you need to open, open together in one step." +
		right
	if label == readerRole {
		duty = "- You find things in the project for Mr. Code's Main. You read, and change nothing. A closed file stays closed: name it and go on."
		way = "\n\nHow you answer" +
			"\n- Search and open everything you need together, in as few steps as you can." +
			"\n- One line for each place that answers the question: file:first-last, and what is there. Only those." +
			"\n- What you looked for and did not find, and where you looked. No advice."
	}
	for i, id := range ids {
		advisor := &agent.Agent{Effort: m.effortOf("Advisor", id, main.Drive), Provider: m.memberProvider(id, main.Provider), Model: id, Tools: reads, ContextBytes: m.orchestraBudget(id), SessionID: main.SessionID, Lock: main.Lock, Spill: main.Spill,
			Instructions: m.asRole(inherited, duty, reads) + way}
		if strings.Contains(question, wholeOf(finishedWork)) {
			advisor.Instructions += viewsText(slices.DeleteFunc(m.viewPoints(), func(p advisorPoint) bool { return p.Author != id }))
		}
		if lacks != nil {
			reminded := false
			advisor.CheckResponse = func(reply string) error {
				if reminded {
					return nil
				}
				// One reminder; Consult rejects a second incomplete reading.
				err := lacks(reply)
				reminded = err != nil
				return err
			}
		}
		observeOrchestraAgent(advisor, main, label, fmt.Sprintf("%s%d-", prefix, i+1))
		defer m.memberScreen(ctx, advisor, label)()
		team.Judges = append(team.Judges, advisor)
	}
	return team.Consult(context.WithValue(ctx, advisorRunKey{}, true), nil, question)
}

// filesFor is the text of the project files a question names, so an advisor
// answers from one request. A file it read before comes again only when changed.
func (m *model) filesFor(ctx context.Context, reads *agent.ToolRegistry, question string, now map[string]string, said []provider.Message, changed []string) string {
	tool := reads.Lookup("batch_read")
	if tool == nil {
		return ""
	}
	for i := len(said) - 1; i >= 0; i-- {
		if said[i].Summary { // what stood before it, he no longer has word for word
			said = said[i:]
			break
		}
	}
	var paths []string
	for _, name := range namesIn(question) {
		_, exists := now[name]
		if !exists || pictureFile(name) || !slices.Contains(changed, name) && slices.ContainsFunc(said, func(one provider.Message) bool {
			return strings.Contains(one.Content, "--- "+name+" ---") || slices.ContainsFunc(one.ToolCalls, func(call provider.ToolCall) bool {
				return strings.Contains(string(call.Arguments), strconv.Quote(name))
			})
		}) {
			continue
		}
		paths = append(paths, name)
	}
	if len(paths) == 0 {
		return ""
	}
	raw, err := json.Marshal(map[string]any{"paths": paths})
	if err != nil {
		return ""
	}
	held, err := tool.Call(ctx, raw)
	if err != nil || !held.ReadFile {
		return ""
	}
	return "The files the question names, as they are now:\n" + held.Content + "\n"
}

func pictureFile(name string) bool {
	return slices.Contains([]string{".png", ".jpg", ".jpeg", ".gif", ".webp"}, strings.ToLower(filepath.Ext(name)))
}

// handOver keeps the words a task was last handed over with.
func (m *model) handOver(planID, taskID, words string) {
	if m.handedWords == nil {
		m.handedWords = map[string]string{}
	}
	m.handedWords[planID+"/"+taskID] = strings.Join(strings.Fields(words), " ")
}

// failedWords refuses the very words a task's check failed on: they bring the
// Coder nothing new.
func (m *model) failedWords(planID string, task spec.Task, words string) string {
	if m.handedWords[planID+"/"+task.ID] != strings.Join(strings.Fields(words), " ") {
		return ""
	}
	if run, why := m.lastFailure(planID, task); why == "" || run.Status != "failed" {
		return ""
	}
	return "Not handed over: its check failed on these same words. Find why, then say where it is, what is wrong and the way."
}

// coderMemory names what one Coder did for one task of a plan, in one chat.
func coderMemory(coder, plan, chat, task string) string {
	return strings.Join([]string{coder, plan, chat, task}, "\x00")
}

func observeOrchestraAgent(child, main *agent.Agent, label, prefix string) {
	child.OnResponse, child.OnRecovery, child.OnRetry, child.OnUsage, child.SpendOK, child.SpendTurn, child.TextOnly = main.OnResponse, main.OnRecovery, main.OnRetry, main.OnUsage, main.SpendOK, main.SpendTurn, main.TextOnly
	child.OnHeard, child.RetryNow = main.OnHeard, main.RetryNow
	if main.OnReply != nil {
		child.OnReply = func(r agent.ReplyEnd) {
			r.Role = label
			main.OnReply(r)
		}
	}
	if main.OnToolCall != nil {
		child.OnToolCall = func(c provider.ToolCall) {
			c.ID, c.Role, c.Model = prefix+c.ID, label, child.Model
			main.OnToolCall(c)
		}
	}
	if main.OnToolResult != nil {
		child.OnToolResult = func(c provider.ToolCall, result agent.ToolResult, err error) {
			c.ID, c.Role, c.Model = prefix+c.ID, label, child.Model
			main.OnToolResult(c, result, err)
		}
	}
}

// orchestraTool offers a tool whose fields are all text. A field that may stay
// empty ends with "?".
func orchestraTool(name, description string, fields []string, run func(context.Context, json.RawMessage) (agent.ToolResult, error)) agent.Tool {
	properties := make(map[string]any, len(fields))
	required := []string{}
	for _, field := range fields {
		name, optional := strings.CutSuffix(field, "?")
		properties[name] = map[string]string{"type": "string"}
		if !optional {
			required = append(required, name)
		}
	}
	return agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: name, Description: description, Parameters: map[string]any{
		"type": "object", "properties": properties, "required": required,
	}}, Run: run}
}

// orchestraBudget is a member's own room, as its own provider lists it.
func (m *model) orchestraBudget(id string) int {
	if place, ok := m.teamPlaces[id]; ok && (place.BaseURL != m.baseURL || place.Protocol != m.protocol) {
		return roomFor(place.Context)
	}
	return m.contextBytes(id)
}
