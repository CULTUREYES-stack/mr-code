package main

import (
	"strings"
	"sync"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

var toolsSeenMu sync.Mutex

// closedTools keeps Main's list of tools the same between talking and working:
// what this conversation's other steps have stays in the list, closed, with
// what opens it. A turn that only reads (a discussion) has its own short list.
func (m *model) closedTools(work *agent.Agent) map[string]agent.ClosedTool {
	if work.Tools.Lookup("propose_plan") == nil {
		return nil
	}
	toolsSeenMu.Lock()
	defer toolsSeenMu.Unlock()
	// A new chat gets its file during its first turn.
	if m.toolsSeen == nil || m.toolsSeenIn != m.sessionPath && m.toolsSeenIn != "" {
		m.toolsSeen = map[string]provider.ToolSpec{}
	}
	m.toolsSeenIn = m.sessionPath
	for _, spec := range work.Tools.Specs() {
		m.toolsSeen[spec.Name] = spec
	}
	closed := map[string]agent.ClosedTool{}
	for name, spec := range m.toolsSeen {
		// One the owner turned off is gone, not closed.
		if work.Tools.Lookup(name) != nil || len(m.withoutDenied([]agent.Tool{agent.ToolFunc{ToolSpec: spec}})) == 0 {
			continue
		}
		closed[name] = agent.ClosedTool{Spec: spec, Why: m.whyClosed(name, work.PlanID != "")}
	}
	return closed
}

// forgetTools starts the list again: another conversation is open.
func (m *model) forgetTools() {
	toolsSeenMu.Lock()
	defer toolsSeenMu.Unlock()
	m.toolsSeen, m.toolsSeenIn = nil, ""
}

// whyClosed is what a closed tool answers: what opens it.
func (m *model) whyClosed(name string, working bool) string {
	switch {
	case working && m.coderModel != "" && name == "git":
		return "git is closed during the work. The Coder runs it through run_command.\n- delegate_task hands the task over."
	case working && m.coderModel != "" && changeTools[name]:
		return name + " is the Coder's during the work.\n- delegate_task hands the task over."
	case working && name == "start_work":
		return "The work is running already."
	case working:
		return name + " is for the talk with the owner, not for the work on the plan."
	case name == "start_work":
		return "The work starts when the owner asks for it."
	case changeTools[name] && !m.launch && !m.guided && !strings.HasPrefix(name, "delegate_"):
		return name + " is closed while a plan is drafted. It opens with the work on an approved plan."
	case m.launch && changeTools[name]:
		return "No project is open.\n- open_project opens the one this belongs in."
	case m.guided && changeTools[name]:
		return "Guided mode: nothing changes while the idea is talked through.\n- /mode developer lets you carry out small orders."
	}
	return name + " opens with the work on an approved plan.\n- start_work, when the owner asks for it."
}
