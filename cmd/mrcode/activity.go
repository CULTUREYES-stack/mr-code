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
		if b.kind != "tool" || (b.toolState != "Done" && b.toolState != "Saved result") {
			break
		}
	}
	if end-start == 1 && m.activityMode != "compact" && !m.blocks[start].groupOpen {
		return start
	}
	return end
}

func (m *model) activitySummary(start, end int) string {
	var reads, searches, skills, scans, commands, changes, other int
	for _, b := range m.blocks[start:end] {
		switch b.toolName {
		case "read_file", "batch_read":
			reads++
		case "search_files", "find_files":
			searches++
		case "load_skill", "read_skill":
			skills++
		case "list_files", "project_map", "go_navigation":
			scans++
		case "run_command":
			commands++
		case "write_file", "edit_file", "apply_patch":
			changes++
		default:
			other++
		}
	}
	var parts []string
	for _, part := range []struct {
		n     int
		label string
	}{{reads, "read"}, {searches, "search"}, {skills, "skill load"}, {scans, "project scan"}, {commands, "command"}, {changes, "change"}, {other, "other step"}} {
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
	label := "Activity"
	if commands+changes+other == 0 {
		label = "Explored project"
	}
	return label + " · " + strings.Join(parts, " · ") + " · click or Ctrl+O to open"
}

func toolDetail(name string, arguments []byte) string {
	switch {
	case name == "run_command":
		if command, ok := commandFromArgs(arguments); ok {
			return "$ " + ansi.Strip(command)
		}
	case name == "read_file":
		var args struct {
			Path          string
			Offset, Limit int
			ByteOffset    *int64 `json:"byte_offset"`
		}
		if json.Unmarshal(arguments, &args) == nil && args.Path != "" {
			label := "Read " + args.Path
			if strings.HasPrefix(args.Path, ".mrcode/artifacts/output-") {
				label = "Saved command output"
			}
			if args.ByteOffset != nil {
				return fmt.Sprintf("%s · byte %d", label, *args.ByteOffset)
			}
			if args.Offset > 0 && args.Limit > 0 {
				return fmt.Sprintf("%s · lines %d–%d", label, args.Offset, args.Offset+args.Limit-1)
			}
			if args.Offset > 0 {
				return fmt.Sprintf("%s · from line %d", label, args.Offset)
			}
			if args.Limit > 0 {
				return fmt.Sprintf("%s · first %d lines", label, args.Limit)
			}
			return label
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
