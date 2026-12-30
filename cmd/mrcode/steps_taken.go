package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// stepsTaken remembers what a turn changed, whoever on the team did it, so a
// turn that is stopped can say what was really done.
type stepsTaken struct {
	mu         sync.Mutex
	wrote, ran []string
}

func (s *stepsTaken) follow(next func(provider.ToolCall, agent.ToolResult, error)) func(provider.ToolCall, agent.ToolResult, error) {
	return func(call provider.ToolCall, result agent.ToolResult, err error) {
		s.add(call, result, err)
		if next != nil {
			next(call, result, err)
		}
	}
}

func (s *stepsTaken) add(call provider.ToolCall, result agent.ToolResult, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var a struct {
		Path, Action string
		Args         []string
	}
	_ = json.Unmarshal(call.Arguments, &a)
	switch call.Name {
	case "write_file", "edit_file":
		if err == nil && !result.IsError && !slices.Contains(s.wrote, a.Path) {
			s.wrote = append(s.wrote, a.Path)
		}
	case "run_command":
		// A command that failed or was stopped may still have changed files.
		if run := result.Execution; run != nil && run.Status != "not run" && run.Status != "hook blocked" {
			s.ran = append(s.ran, firstLineOf(run.Command)+" ("+run.Status+")")
		}
	case "git":
		if err == nil && !result.IsError {
			s.ran = append(s.ran, strings.TrimSpace("git "+a.Action+" "+strings.Join(a.Args, " ")))
		}
	}
}

// note states the changes of a stopped turn for the model's next reply.
func (s *stepsTaken) note() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.wrote)+len(s.ran) == 0 {
		return "That turn ended before it wrote a file or ran a command."
	}
	var out strings.Builder
	out.WriteString("That turn ended before it was finished. What it did is still there:")
	if len(s.wrote) > 0 {
		fmt.Fprintf(&out, "\nFiles written (%d): %s", len(s.wrote), strings.Join(s.wrote, ", "))
	}
	if len(s.ran) > 0 {
		last := s.ran[max(0, len(s.ran)-12):]
		count := fmt.Sprint(len(s.ran))
		if len(last) < len(s.ran) {
			count = fmt.Sprintf("the last %d of %d", len(last), len(s.ran))
		}
		fmt.Fprintf(&out, "\nCommands run (%s): %s", count, strings.Join(last, "; "))
	}
	return out.String()
}

const plannedFileAction = "Change a planned file"

// askForPlanned keeps building inside the work: write_file and edit_file change
// a file an unfinished task of the open plan builds only with the owner's yes,
// once a turn. A command has its own card.
func (m *model) askForPlanned(work *agent.Agent, plan spec.Spec) {
	accepted := map[string]bool{}
	before := work.BeforeTool
	work.BeforeTool = func(ctx context.Context, call provider.ToolCall) error {
		if before != nil {
			if err := before(ctx, call); err != nil {
				return err
			}
		}
		if call.Name != "write_file" && call.Name != "edit_file" {
			return nil
		}
		var a struct{ Path string }
		if json.Unmarshal(call.Arguments, &a) != nil || m.project.Outside(a.Path) {
			return nil
		}
		path := filepath.ToSlash(filepath.Clean(a.Path))
		if rel, err := filepath.Rel(m.root, a.Path); err == nil && filepath.IsAbs(a.Path) {
			path = filepath.ToSlash(rel)
		}
		if accepted[path] {
			return nil
		}
		board, err := m.evaluateSpec(ctx, plan)
		if err != nil || !board.Pending {
			return err
		}
		for i, task := range plan.Tasks {
			if len(task.Touches) == 0 || !task.AllowsPath(path) || i < len(board.Rows) && board.Rows[i].Passed {
				continue
			}
			ok, err := m.project.ApproveCommand(ctx, plannedFileAction, "Path: "+path+"\nTask "+task.ID+" of the open plan builds this file, and is not finished. This changes it now, outside the plan's work.")
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("the owner keeps %s for task %s of the open plan; call start_work to build it there", path, task.ID)
			}
			accepted[path] = true
			return nil
		}
		return nil
	}
}

// lastWork is what the last order without a plan did, for a new conversation or
// another model. A plan keeps its own progress record.
type lastWork struct{ Session, At, Text string }

func (m *model) lastWorkPath() string { return filepath.Join(m.stateDir, "last-work.json") }

// keepLastWork records an order that changed files, in plain words.
func (m *model) keepLastWork(asked string, did *stepsTaken, stopped error) {
	did.mu.Lock()
	wrote, ran := slices.Clone(did.wrote), slices.Clone(did.ran)
	did.mu.Unlock()
	if len(wrote) == 0 || m.stateDir == "" {
		return
	}
	text := "- Asked: " + cutWords(m.project.Hide(firstLineOf(strings.TrimSpace(asked)))) + "\n- Files changed: " + strings.Join(wrote, ", ")
	if len(ran) > 0 {
		text += "\n- Commands, the last ones: " + m.project.Hide(strings.Join(ran[max(0, len(ran)-6):], "; "))
	}
	if stopped != nil {
		text += "\n- It stopped before it was finished: " + cutWords(m.project.Hide(stopped.Error()))
	} else {
		text += "\n- The turn ended by itself."
	}
	data, err := json.Marshal(lastWork{m.sessionPath, time.Now().Format("2006-01-02 15:04"), text})
	if err == nil {
		err = writeState(m.lastWorkPath(), data, false)
	}
	if err != nil {
		logEvent("progress", "last work not saved", err)
	}
}

// lastWorkWords is that record for another conversation than the one it is of.
func (m *model) lastWorkWords() string {
	var last lastWork
	data, err := os.ReadFile(m.lastWorkPath())
	if err != nil || json.Unmarshal(data, &last) != nil || last.Session == m.sessionPath {
		return ""
	}
	return "\n\nThe last order here, in another conversation (" + last.At + ")\n" + last.Text
}

// usersWait is the longest a card waits to hear who uses a file.
const usersWait = 3 * time.Second

// tellUsers says who else uses a file a direct order changes, once a turn for a
// file. It is read beside the work, which never waits for it: it comes with the
// result of the first step that ends after it is known.
func (m *model) tellUsers(work *agent.Agent) {
	var mu sync.Mutex
	found := map[string]chan string{}
	var due []string // changed, and not told yet
	changed := func(call provider.ToolCall) string {
		var a struct{ Path string }
		if call.Name != "write_file" && call.Name != "edit_file" || json.Unmarshal(call.Arguments, &a) != nil || m.project.Outside(a.Path) {
			return ""
		}
		if rel, err := filepath.Rel(m.root, a.Path); err == nil && filepath.IsAbs(a.Path) {
			a.Path = rel
		}
		return filepath.ToSlash(filepath.Clean(a.Path))
	}
	before, after := work.BeforeTool, work.AfterTool
	work.BeforeTool = func(ctx context.Context, call provider.ToolCall) error {
		if path := changed(call); path != "" {
			mu.Lock()
			if found[path] == nil {
				users := make(chan string, 1)
				found[path] = users
				go func() {
					defer close(users)
					users <- strings.TrimSpace(m.usersOf(ctx, spec.Task{Touches: []string{path}}))
				}()
			}
			mu.Unlock()
		}
		if before != nil {
			return before(ctx, call)
		}
		return nil
	}
	work.AfterTool = func(ctx context.Context, call provider.ToolCall, result *agent.ToolResult) error {
		mu.Lock()
		if path := changed(call); path != "" && !result.IsError && !slices.Contains(due, path) {
			due = append(due, path)
		}
		due = slices.DeleteFunc(due, func(path string) bool {
			select {
			case said := <-found[path]:
				if said != "" {
					result.Content += "\n" + agent.NotePrefix + said
				}
				return true
			default:
				return false
			}
		})
		mu.Unlock()
		if after != nil {
			return after(ctx, call, result)
		}
		return nil
	}
}

// holdWhileChanging keeps two windows from changing one project at once: the
// first change of a conversation takes the same lock the work takes, until
// the turn ends. A card sent in this turn waits for the owner: no file is
// written before they answer it, and Main can still check with a command.
func (m *model) holdWhileChanging(work *agent.Agent) func() {
	var held io.Closer
	before, waited := work.BeforeTool, m.waitingCards()
	work.BeforeTool = func(ctx context.Context, call provider.ToolCall) error {
		changes := slices.Contains([]string{"write_file", "edit_file", "run_command"}, call.Name) || call.Name == "git" && !tools.GitReads(call.Arguments) || startsApp(call)
		if now := m.waitingCards(); changes && call.Name != "run_command" && !startsApp(call) && now != "" && now != waited {
			return errors.New("not run: what you sent waits for the owner on its card. Correct it with its propose tool, or end your reply")
		}
		if held == nil && changes {
			lock, err := m.lockWork()
			if err != nil {
				return err
			}
			held = lock
		}
		if before != nil {
			return before(ctx, call)
		}
		return nil
	}
	return func() {
		if held != nil {
			_ = held.Close()
		}
	}
}

// waitingCards is the text of what waits for the owner's answer in this chat.
func (m *model) waitingCards() string {
	card, _ := m.waitingBegin()
	path, _ := m.ownDraft()
	plan, _ := os.ReadFile(path)
	return string(card.blueprint) + string(plan)
}
