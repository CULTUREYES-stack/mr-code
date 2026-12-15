package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

type orchestraTaskKey struct{}

// coderReport is how the Coder ends a handoff, wherever in its reply.
var coderReport = regexp.MustCompile(`(?m)^[\s*_#>-]*(READY|NEEDS_MAIN)\b`)

// coderRunKey marks a step the Coder takes, apart from Main's own check.
type coderRunKey struct{}

var errOrchestraTaskChanged = errors.New("the next open task changed")

func (m *model) runOrchestra(ctx context.Context, work *agent.Agent, history []provider.Message, text string, events func(agent.JudgeEvent)) (agent.Turn, error) {
	emitRole := func(role, model, kind, text string) {
		if events != nil {
			events(agent.JudgeEvent{Role: role, Model: model, Kind: kind, Text: text})
		}
	}
	var talkTools []agent.Tool
	if m.reviewTools != nil {
		for _, spec := range m.reviewTools.Specs() {
			talkTools = append(talkTools, m.reviewTools.Lookup(spec.Name))
		}
	}
	// consultedFor is the task the advisors were last asked about; a brief to
	// the Coder, or Main's own edit, waits until they have been asked about
	// the current one.
	consultedFor := ""
	currentTask := func(ctx context.Context) (string, error) {
		board, err := m.evaluateSpec(ctx, m.readSpec())
		if err != nil || !board.Pending {
			return "", err
		}
		return board.NextID, nil
	}
	askAdvisorsFirst := func(ctx context.Context) error {
		if len(m.judgeModels) == 0 || !work.Drive {
			return nil
		}
		id, err := currentTask(ctx)
		if err != nil || id == "" || consultedFor == id {
			return err
		}
		return fmt.Errorf("your advisors (%s) have not been asked about task %s yet: ask them with consult_specialist role=advisors, then act with their view", strings.Join(m.judgeModels, ", "), id)
	}
	mainTools := slices.Clone(talkTools)
	if m.coderModel == "" && work.Tools != nil {
		mainTools = mainTools[:0]
		for _, spec := range work.Tools.Specs() {
			if work.PlanID != "" && spec.Name == "todo_list" {
				continue
			}
			tool := work.Tools.Lookup(spec.Name)
			if spec.Name == "write_file" || spec.Name == "edit_file" {
				edit := tool
				tool = agent.ToolFunc{ToolSpec: spec, Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
					if err := askAdvisorsFirst(ctx); err != nil {
						return agent.ToolResult{Content: err.Error(), IsError: true, NotRun: true}, nil
					}
					return edit.Call(ctx, raw)
				}}
			}
			mainTools = append(mainTools, tool)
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
				if (readTools[spec.Name] || workTools[spec.Name] || work.PlanID == "") && !(work.PlanID != "" && spec.Name == "todo_list") {
					mainTools = append(mainTools, work.Tools.Lookup(spec.Name))
				}
			}
		}
	}
	role := *work
	// The verifier holds the original tools and callbacks from the shared driver.
	// Only Main's verification call can run a shell command in an Orchestra turn.
	var fatal error
	handoffs := 0
	consultations := 0
	delegating := false
	work.Instructions += "\n\nYou are the Main model working inside Mr. Code. Mr. Code controls the locked blueprint, permissions, checks, and completion. Consult a read-only advisor or hand off the current locked task to a Coder when useful or when the owner asks. For a handoff, provide the current task ID and focused instructions. Mr. Code runs the exact locked check when the Coder reports ready. Use actual results before deciding what to do next."
	if m.coderModel != "" {
		work.Instructions += " Use the configured Coder for edits; it keeps what it did in earlier handoffs."
	}
	if len(m.judgeModels) > 0 {
		work.Instructions += " The owner set advisors. During planned work, ask them (consult_specialist role=advisors) about each task before you brief the Coder or edit, and again after the Coder's work before you go on."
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
			return errors.New("pick a model from the active provider catalog or use Main for this role")
		}
		if m.project == nil || m.project.ApproveCommand == nil {
			return errors.New("this extra model needs owner approval")
		}
		ok, err := m.project.ApproveCommand(ctx, "Assign model", "Role: "+purpose+"\nModel: "+id+"\nFolder: "+m.root)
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
		mainTools = append(mainTools, orchestraTool("find_team_models", "Find model IDs from the current provider when the owner wants a different model or Main needs help.", []string{"query"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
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
		names := slices.Clone(m.judgeModels)
		for name := range m.specialists {
			names = append(names, name)
		}
		slices.Sort(names)
		if len(names) > 0 {
			work.Instructions += "\nConfigured advisors and specialists: " + strings.Join(names, ", ")
		}
		mainTools = append(mainTools, orchestraTool("consult_specialist", "Ask the owner's advisors all at once (role=advisors), a configured specialist, a model ID from the provider catalog, or an independent read-only instance of Main (role=main). Every answer comes back, a failed one included.", []string{"role", "question"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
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
				if err := allowModel(ctx, "Advisor", id); err != nil {
					return agent.ToolResult{Content: err.Error(), IsError: true}, nil
				}
				ids = []string{id}
			}
			team := agent.Team{OnJudgeEvent: func(event agent.JudgeEvent) {
				emitRole(label, event.Model, event.Kind, event.Text)
			}}
			for _, id := range ids {
				advisor := &agent.Agent{Provider: work.Provider, Model: id, Tools: m.reviewTools, ContextBytes: m.orchestraBudget(id), SessionID: work.SessionID,
					Instructions: role.Instructions + "\n\nYou are a read-only advisor to Main (" + label + "), not Main. Main asks you one question, at the end of its message. Answer that question, first and directly, from your own knowledge and from what you read in the project: what will go wrong, what you would do, and why, with file names or facts. Main already knows the plan, the board and what is done, so never report status, repeat the situation back, or say whether the owner is needed. When you would change nothing, say so in one sentence and name the biggest risk left."}
				consultations++
				observeOrchestraAgent(advisor, work, fmt.Sprintf("specialist-%d-", consultations))
				team.Judges = append(team.Judges, advisor)
			}
			question := "Project request:\n" + text
			if work.Drive {
				// Reading the board only: asking a specialist never runs checks.
				board, err := m.evaluateSpec(ctx, m.readSpec())
				if err != nil {
					return agent.ToolResult{}, err
				}
				question += "\n\nBackground, the plan's board now:\n" + board.Summary() + "\n" + board.Details
			}
			question += "\n\nThe question to answer:\n" + args.Question
			findings := team.Consult(ctx, nil, question)
			if label == "Advisor" && len(m.judgeModels) > 0 && work.Drive {
				if id, err := currentTask(ctx); err == nil {
					consultedFor = id
				}
			}
			return agent.ToolResult{Content: findings}, nil
		}))
	}
	plan := m.readSpec()
	if work.PlanID != "" && len(plan.Tasks) != 0 {
		coderTools := slices.Clone(talkTools)
		for _, name := range []string{"write_file", "edit_file", "run_command"} {
			if tool := role.Tools.Lookup(name); tool != nil && !slices.ContainsFunc(coderTools, func(t agent.Tool) bool { return t.Spec().Name == name }) {
				coderTools = append(coderTools, tool)
			}
		}
		coderRegistry, err := agent.NewToolRegistry(coderTools...)
		if err != nil {
			return agent.Turn{}, err
		}
		mainTools = append(mainTools, orchestraTool("delegate_task", "Give a Coder instructions for the current locked task. Leave model_id blank for the configured Coder or Main. A different catalog model needs owner approval. Mr. Code runs the exact check after the report.", []string{"task_id", "instructions", "model_id"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct {
				ID           string `json:"task_id"`
				Instructions string
				ModelID      string `json:"model_id"`
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return agent.ToolResult{}, err
			}
			if delegating || strings.TrimSpace(args.Instructions) == "" {
				return agent.ToolResult{Content: "Hand off one task at a time, with your instructions.", IsError: true}, nil
			}
			if err := askAdvisorsFirst(ctx); err != nil {
				return agent.ToolResult{Content: err.Error(), IsError: true, NotRun: true}, nil
			}
			board, err := m.evaluateSpec(ctx, plan)
			if err != nil {
				fatal = err
				return agent.ToolResult{}, err
			}
			progress := "Recorded proof:\n" + board.Summary() + "\n" + board.Details
			task, found := plan.Task(board.NextID)
			if !work.Drive || !board.Pending || !found || task.ID != args.ID {
				return agent.ToolResult{Content: "Hand off only the current open task from the locked blueprint: task " + board.NextID + ".", IsError: true}, nil
			}
			coderID := strings.TrimSpace(args.ModelID)
			if coderID == "" {
				coderID = m.coderModel
				if coderID == "" {
					coderID = work.Model
				}
			}
			if coderID != m.coderModel {
				if err := allowModel(ctx, "Coder", coderID); err != nil {
					return agent.ToolResult{Content: err.Error(), IsError: true}, nil
				}
			}
			delegating = true
			defer func() { delegating = false }()
			handoffs++
			prefix := fmt.Sprintf("orchestra-%d-", handoffs)
			coder := agent.Agent{Provider: work.Provider, Model: coderID, Tools: coderRegistry, ContextBytes: m.orchestraBudget(coderID), SessionID: work.SessionID,
				// The same steps as Main's tools: the plan's own check runs as
				// approved with the plan, and a large result is saved, not sent.
				BeforeTool: role.BeforeTool, AfterTool: role.AfterTool, ToolContext: role.ToolContext, Spill: role.Spill,
				Instructions: role.Instructions + "\nYou are the Coder. Apply Main's instructions only within the current task. Use file tools for changes. Begin your final reply with READY: when Main can run the acceptance check, or NEEDS_MAIN: followed by a specific obstacle. Main runs the locked check."}
			coder.CheckResponse = func(reply string) error {
				if coderReport.MatchString(reply) {
					return nil
				}
				return errors.New("report READY: with the changes made, or NEEDS_MAIN: with the obstacle")
			}
			observeOrchestraAgent(&coder, work, prefix)
			// The Coder's words show live under its own name.
			coder.OnText, coder.OnThinking = role.OnText, role.OnThinking
			memory := coderID + "\x00" + plan.ID + "\x00" + m.sessionPath
			var changes []string
			showResult := coder.OnToolResult
			coder.OnToolResult = func(call provider.ToolCall, result agent.ToolResult, err error) {
				if showResult != nil {
					showResult(call, result, err)
				}
				if call.Name == "write_file" || call.Name == "edit_file" {
					line := result.Content
					if err != nil {
						line = err.Error()
					}
					changes = append(changes, firstLineOf(line))
				}
			}
			emitRole("Coder", coder.Model, "start", "Task "+task.ID+": "+task.Name)
			taskCtx := context.WithValue(ctx, orchestraTaskKey{}, task.ID)
			turn, err := coder.RunTurn(context.WithValue(taskCtx, coderRunKey{}, true), m.coderHistory[memory], args.Instructions+"\n\n"+progress)
			if len(turn.Messages) > 0 {
				if m.coderHistory == nil {
					m.coderHistory = map[string][]provider.Message{}
				}
				m.coderHistory[memory] = turn.Messages
			}
			// After the Coder's work, the advisors are asked again before
			// Main goes on.
			consultedFor = ""
			var editReport string
			if len(changes) > 0 {
				editReport = "\nRecorded edits:\n" + strings.Join(changes[max(0, len(changes)-8):], "\n")
			}
			if err != nil {
				if ctx.Err() == nil {
					emitRole("Coder", coder.Model, "error", friendlyError(err))
				}
				// Stopping and the owner's own no end the turn; every other
				// Coder failure goes back to Main to decide.
				if ctx.Err() != nil || errors.Is(err, errDeclined) {
					fatal = fmt.Errorf("Coder %s: %w", coderID, err)
					return agent.ToolResult{}, fatal
				}
				return agent.ToolResult{Content: fmt.Sprintf("Coder %s did not finish the handoff: %s%s\nInspect the saved files. If another handoff is needed, write a focused next instruction for this same task based on what remains.", coderID, friendlyError(err), editReport), IsError: true}, nil
			}
			emitRole("Coder", coder.Model, "end", "")
			report := fmt.Sprintf("Coder %s: %s%s", coderID, turn.AssistantText, editReport)
			// A Coder that asks for Main goes back to Main to decide. One that
			// paused may have finished the work: the check says.
			if found := coderReport.FindStringSubmatch(turn.AssistantText); len(found) > 0 && found[1] == "NEEDS_MAIN" || turn.NeedsOwner && len(changes) == 0 {
				return agent.ToolResult{Content: report, IsError: true}, nil
			}
			command, _ := json.Marshal(map[string]string{"command": task.Check})
			emitRole("Mr. Code", "", "verify", checkingLine(task.ID, task.Check))
			verifier := role
			verifier.AfterTool = func(ctx context.Context, call provider.ToolCall, result *agent.ToolResult) error {
				fatal = role.AfterTool(ctx, call, result)
				return fatal
			}
			verifier.RecordExecution = func(run provider.Execution) error {
				fatal = errors.Join(fatal, role.RecordExecution(run))
				return fatal
			}
			result, err := verifier.RunTool(taskCtx, provider.ToolCall{ID: prefix + "proof", Name: "run_command", Arguments: command})
			if err != nil {
				if fatal == nil && (errors.Is(err, errOrchestraTaskChanged) || result.Execution != nil && result.Execution.Status == "failed" && result.Execution.ExitCode != nil) {
					return agent.ToolResult{Content: report + "\nMain's check: " + err.Error() + "\n" + result.Content, IsError: true}, nil
				}
				fatal = fmt.Errorf("Main could not verify task %s: %w", task.ID, err)
				return agent.ToolResult{Content: report + "\nMain's check: " + result.Content}, fatal
			}
			return agent.ToolResult{Content: report + "\nMain's check: " + result.Content, IsError: result.IsError}, nil
		}))
		// The handoff itself has no file effects. Its nested writes and check
		// each enter the original tool guard under the same project lock.
		work.BeforeTool = func(ctx context.Context, call provider.ToolCall) error {
			if call.Name == "delegate_task" {
				return nil
			}
			return role.BeforeTool(ctx, call)
		}
		work.AfterTool = func(ctx context.Context, call provider.ToolCall, result *agent.ToolResult) error {
			if call.Name == "delegate_task" {
				return fatal
			}
			return role.AfterTool(ctx, call, result)
		}
	}
	// In chat, handing off a task is asking for the plan's work: the same step
	// as start_work, which opens the plan card when the plan still waits.
	if start := slices.IndexFunc(mainTools, func(t agent.Tool) bool { return t.Spec().Name == "start_work" }); start >= 0 && work.PlanID == "" {
		begin := mainTools[start]
		mainTools = append(mainTools, orchestraTool("delegate_task", "Only while the plan's work runs. From chat it starts (or continues) that work, the same as start_work.", []string{"task_id", "instructions", "model_id"}, func(ctx context.Context, _ json.RawMessage) (agent.ToolResult, error) {
			return begin.Call(ctx, json.RawMessage("{}"))
		}))
	}
	registry, err := agent.NewToolRegistry(mainTools...)
	if err != nil {
		return agent.Turn{}, err
	}
	work.Tools = registry
	return work.RunTurn(ctx, history, text)
}

func observeOrchestraAgent(child, main *agent.Agent, prefix string) {
	child.OnResponse, child.OnRecovery, child.OnRetry, child.OnUsage, child.SpendOK, child.TextOnly = main.OnResponse, main.OnRecovery, main.OnRetry, main.OnUsage, main.SpendOK, main.TextOnly
	if main.OnToolCall != nil {
		child.OnToolCall = func(c provider.ToolCall) { c.ID = prefix + c.ID; main.OnToolCall(c) }
	}
	if main.OnToolResult != nil {
		child.OnToolResult = func(c provider.ToolCall, result agent.ToolResult, err error) {
			c.ID = prefix + c.ID
			main.OnToolResult(c, result, err)
		}
	}
}

func orchestraTool(name, description string, fields []string, run func(context.Context, json.RawMessage) (agent.ToolResult, error)) agent.Tool {
	properties := make(map[string]any, len(fields))
	for _, field := range fields {
		properties[field] = map[string]string{"type": "string"}
	}
	return agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: name, Description: description, Parameters: map[string]any{
		"type": "object", "properties": properties, "required": fields,
	}}, Run: run}
}

func (m *model) orchestraBudget(id string) int { return m.contextBytes(id) }
