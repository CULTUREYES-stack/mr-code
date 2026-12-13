package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

type orchestraTaskKey struct{}

var errOrchestraTaskChanged = errors.New("the next open task changed")

func (m *model) runOrchestra(ctx context.Context, work *agent.Agent, history []provider.Message, text string, events func(agent.JudgeEvent)) (agent.Turn, error) {
	work.WaitForModel = m.coderModel != ""
	emitRole := func(role, model, kind, text string) {
		if events != nil {
			events(agent.JudgeEvent{Role: role, Model: model, Kind: kind, Text: text})
		}
	}
	var readTools []agent.Tool
	if m.reviewTools != nil {
		for _, spec := range m.reviewTools.Specs() {
			readTools = append(readTools, m.reviewTools.Lookup(spec.Name))
		}
	}
	mainTools := slices.Clone(readTools)
	if m.coderModel == "" && work.Tools != nil {
		mainTools = mainTools[:0]
		for _, spec := range work.Tools.Specs() {
			if work.PlanID != "" && spec.Name == "todo_list" {
				continue
			}
			mainTools = append(mainTools, work.Tools.Lookup(spec.Name))
		}
	} else if ask := work.Tools.Lookup("ask_owner"); ask != nil {
		mainTools = append(mainTools, ask)
	}
	role := *work
	// The verifier holds the original tools and callbacks from the shared driver.
	// Only Main's verification call can run a shell command in an Orchestra turn.
	var fatal error
	handoffs := 0
	consultations := 0
	delegated := false
	work.Instructions += "\n\nYou are the Main model working inside Mr. Code. Mr. Code controls the locked blueprint, permissions, checks, and completion. A saved plan is context, not a request to start work. Answer greetings and questions directly. Work only when the owner asks or approves the plan. Consult a read-only advisor or hand off the current locked task to a Coder when useful or when the owner asks. For a handoff, provide the current task ID and focused instructions. Mr. Code runs the exact locked check when the Coder reports ready. Use actual results before deciding what to do next."
	if m.coderModel != "" {
		work.Instructions += " Use the configured Coder for edits."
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
		mainTools = append(mainTools, orchestraTool("consult_specialist", "Ask a configured specialist, a model ID from the provider catalog, or an independent read-only instance of Main (role=main).", []string{"role", "question"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct{ Role, Question string }
			if err := json.Unmarshal(raw, &args); err != nil {
				return agent.ToolResult{}, err
			}
			id := m.specialists[args.Role]
			label := "Advisor"
			if id != "" {
				label = "Specialist · " + args.Role
			}
			if id == "" && slices.Contains(m.judgeModels, args.Role) {
				id = args.Role
			}
			if strings.TrimSpace(args.Question) == "" {
				return agent.ToolResult{}, errors.New("provide a focused question for the advisor")
			}
			if id == "" {
				id = strings.TrimSpace(args.Role)
				if id == "" || id == "main" {
					id = work.Model
				}
				if err := allowModel(ctx, "Advisor", id); err != nil {
					return agent.ToolResult{}, err
				}
			}
			advisor := &agent.Agent{Provider: work.Provider, Model: id, Tools: m.reviewTools, ContextBytes: m.orchestraBudget(id),
				Instructions: role.Instructions + "\nYou are the read-only specialist " + args.Role + ". Send Main evidence and a recommendation. Main decides what to tell the Coder. Only the locked project checks establish proof."}
			consultations++
			work.WaitForModel = true
			observeOrchestraAgent(advisor, work, fmt.Sprintf("specialist-%d-", consultations))
			team := agent.Team{Judges: []*agent.Agent{advisor}, OnJudgeEvent: func(event agent.JudgeEvent) {
				emitRole(label, event.Model, event.Kind, event.Text)
			}}
			question := "Project request:\n" + text + "\n\nQuestion from Main:\n" + args.Question
			if work.Progress != nil {
				progress, _, err := work.Progress(ctx, nil)
				if err != nil {
					return agent.ToolResult{}, err
				}
				question += progress
			}
			findings := team.Consult(ctx, nil, question)
			if findings == "" {
				findings = "The specialist had no finding to add. Continue from the available project evidence."
			}
			return agent.ToolResult{Content: findings}, nil
		}))
	}
	plan := m.readSpec()
	if work.PlanID != "" && len(plan.Tasks) != 0 {
		coderTools := slices.Clone(readTools)
		for _, name := range []string{"write_file", "edit_file"} {
			if tool := role.Tools.Lookup(name); tool != nil {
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
			if delegated || strings.TrimSpace(args.Instructions) == "" {
				return agent.ToolResult{}, errors.New("delegate one task at a time with your approved instructions")
			}
			progress, pending, err := work.Progress(ctx, nil)
			if err != nil {
				fatal = err
				return agent.ToolResult{}, err
			}
			board, err := m.evaluateSpec(ctx, plan)
			if err != nil {
				fatal = err
				return agent.ToolResult{}, err
			}
			task, found := plan.Task(board.NextID)
			if !work.Drive || !pending || !found || task.ID != args.ID {
				return agent.ToolResult{}, errors.New("delegate only the current open task from the locked blueprint")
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
					return agent.ToolResult{}, err
				}
			}
			delegated = true
			work.WaitForModel = true
			handoffs++
			prefix := fmt.Sprintf("orchestra-%d-", handoffs)
			coder := agent.Agent{Provider: work.Provider, Model: coderID, Tools: coderRegistry, ContextBytes: m.orchestraBudget(coderID),
				BeforeTool: role.BeforeTool, AfterTool: role.AfterTool,
				Instructions: role.Instructions + "\nYou are the Coder. Apply Main's instructions only within the current task. Use file tools for changes. Begin your final reply with READY: when Main can run the acceptance check, or NEEDS_MAIN: followed by a specific obstacle. Main runs the locked check."}
			coder.CheckResponse = func(reply string) error {
				reply = strings.TrimSpace(reply)
				if strings.HasPrefix(reply, "READY:") || strings.HasPrefix(reply, "NEEDS_MAIN:") {
					return nil
				}
				return errors.New("report READY: with the changes made, or NEEDS_MAIN: with the obstacle")
			}
			observeOrchestraAgent(&coder, work, prefix)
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
			emitRole("Coder", coder.Model, "start", "Task "+task.ID+": "+args.Instructions)
			taskCtx := context.WithValue(ctx, orchestraTaskKey{}, task.ID)
			turn, err := coder.RunTurn(taskCtx, nil, args.Instructions+progress)
			var editReport string
			if len(changes) > 0 {
				editReport = "\nRecorded edits:\n" + strings.Join(changes[max(0, len(changes)-8):], "\n")
			}
			if err != nil {
				emitRole("Coder", coder.Model, "error", friendlyError(err))
				if errors.Is(err, agent.ErrEmptyModelReply) || errors.Is(err, agent.ErrModelContext) {
					return agent.ToolResult{Content: fmt.Sprintf("Coder %s did not finish the handoff: %s%s\nInspect the saved files. If another handoff is needed, write a focused next instruction for this same task based on what remains.", coderID, err, editReport), IsError: true}, nil
				}
				fatal = fmt.Errorf("Coder %s: %w", coderID, err)
				return agent.ToolResult{}, fatal
			}
			emitRole("Coder", coder.Model, "say", turn.AssistantText)
			report := fmt.Sprintf("Coder %s: %s%s", coderID, turn.AssistantText, editReport)
			if strings.HasPrefix(strings.TrimSpace(turn.AssistantText), "NEEDS_MAIN:") {
				return agent.ToolResult{Content: report, IsError: true}, nil
			}
			command, _ := json.Marshal(map[string]string{"command": task.Check})
			emitRole("Main", work.Model, "verify", "Checking task "+task.ID+": "+task.Check)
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
		work.OnRoundComplete = func(messages []provider.Message) {
			delegated = false
			if role.OnRoundComplete != nil {
				role.OnRoundComplete(messages)
			}
		}
	}
	registry, err := agent.NewToolRegistry(mainTools...)
	if err != nil {
		return agent.Turn{}, err
	}
	work.Tools = registry
	return work.RunTurn(ctx, history, text)
}

func observeOrchestraAgent(child, main *agent.Agent, prefix string) {
	child.WaitForModel = true
	child.OnResponse, child.OnRecovery, child.OnRetry, child.OnUsage = main.OnResponse, main.OnRecovery, main.OnRetry, main.OnUsage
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

func (m *model) orchestraBudget(id string) int {
	if limit := m.contextLimits[id]; limit > 0 {
		return min(contextBudgetBytes, limit*2)
	}
	return contextBudgetBytes
}
