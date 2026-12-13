package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

func discoveryTool(name string) bool {
	switch name {
	case "read_file", "batch_read", "list_files", "search_files", "find_files", "project_map", "go_navigation", "load_skill", "read_skill":
		return true
	}
	return false
}

func (m *model) activityEnd(start int) int {
	if m.activityMode == "full" {
		return start
	}
	end := start
	for ; end < len(m.blocks); end++ {
		b := m.blocks[end]
		if b.kind != "tool" || !discoveryTool(b.toolName) || (b.toolState != "Done" && b.toolState != "Saved result") {
			break
		}
	}
	if end-start == 1 && m.activityMode != "compact" && !m.blocks[start].groupOpen {
		return start
	}
	return end
}

func (m *model) activitySummary(start, end int) string {
	var reads, searches, skills, other int
	for _, b := range m.blocks[start:end] {
		switch b.toolName {
		case "read_file", "batch_read":
			reads++
		case "search_files", "find_files":
			searches++
		case "load_skill", "read_skill":
			skills++
		default:
			other++
		}
	}
	var parts []string
	for _, part := range []struct {
		n     int
		label string
	}{{reads, "read"}, {searches, "search"}, {skills, "skill load"}, {other, "project scan"}} {
		if part.n == 0 {
			continue
		}
		label := part.label
		if part.n != 1 {
			if label == "search" {
				label += "e"
			}
			label += "s"
		}
		parts = append(parts, fmt.Sprintf("%d %s", part.n, label))
	}
	return "Explored project · " + strings.Join(parts, " · ")
}

func toolDetail(name string, arguments []byte) string {
	switch {
	case name == "run_command":
		if command, ok := commandFromArgs(arguments); ok {
			return "$ " + ansi.Strip(command)
		}
	case discoveryTool(name) && len(arguments) > 0:
		return name + " " + ansi.Strip(string(arguments))
	case name == "consult_specialist" || name == "delegate_task":
		var args struct{ Question, Instructions string }
		if json.Unmarshal(arguments, &args) == nil {
			return ansi.Strip(args.Question + args.Instructions)
		}
	}
	return ""
}

func (m *model) toolOutputOpen(b transcriptBlock) bool {
	return b.open || (m.activityMode == "full" && !b.foldedInFull)
}

func (m *model) navigateActivity(direction int) {
	var rows []int
	for row := range m.toolRows {
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return
	}
	sort.Ints(rows)
	at := len(rows) - 1
	if m.activityFocus != nil {
		for i, row := range rows {
			if m.toolRows[row] == *m.activityFocus {
				at = min(len(rows)-1, max(0, i+direction))
				break
			}
		}
	}
	id := m.toolRows[rows[at]]
	m.activityFocus = &id
	if direction == 0 {
		m.toggleTool(id)
		return
	}
	m.refreshTranscript()
	m.revealActivity(id)
}

func (m *model) turnPhase() string {
	switch {
	case m.cancelRequested:
		return "Cancelling"
	case m.pending != nil:
		return "Waiting for you"
	case strings.HasPrefix(m.status, "Waiting for review"):
		return "Advisor reviewing"
	case strings.HasPrefix(m.status, "Waiting for model"):
		return "Thinking"
	case strings.HasPrefix(m.status, "Writing"):
		return "Responding"
	case strings.HasPrefix(m.status, "Running locked check"):
		return "Verifying"
	case strings.HasPrefix(m.status, "Running"):
		return "Running tool"
	case strings.HasPrefix(m.status, "Reworking"):
		return "Reworking"
	case strings.HasPrefix(m.status, "Waiting to retry"):
		return "Retrying"
	case strings.HasPrefix(m.status, "Stream stalled"):
		return "Reconnecting"
	default:
		return "Working"
	}
}

func (m *model) activeOrchestraRole() (string, string) {
	if m.orchestraRole != "" {
		return m.orchestraRole, m.orchestraModel
	}
	return "Main", m.modelName
}

func modelRetryMessage(reason string, attempt int) string {
	message := "Provider connection interrupted"
	switch reason {
	case "empty":
		message = "Model sent an empty reply"
	case "context":
		message = "Model ran out of room; retrying with less history"
	}
	return fmt.Sprintf("Retry %d · %s", attempt, message)
}
