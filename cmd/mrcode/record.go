package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// A project's MRCODE.md holds the owner's rules and notes, a log of approved,
// proven and closed plans, and the open plan. It is written at those moments,
// never on opening. Models follow the sealed copy in Mr. Code's folder, so
// editing the file never changes the plan.

var recordMu sync.Mutex

const (
	recordNotes = "### Notes"
	recordLog   = "### Log"
	recordPlan  = "### Open plan"
)

// readRecord returns the record part of the project's MRCODE.md.
func (m *model) readRecord() string {
	if m.launch || m.root == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(m.root, tools.OwnRules))
	if err != nil {
		return ""
	}
	_, record := tools.SplitRecord(string(data))
	return record
}

// recordParts reads the notes, the log and the plan out of a record. The plan
// comes last, so a line in it is never taken for a note or a log line.
func recordParts(record string) (notes, log []string, plan string) {
	// A record written more than once (an older Mr. Code took a mark quoted in
	// a plan for its own) holds stacked copies: their notes and log are merged,
	// and the last copy's plan is the plan.
	lines := strings.Split(record, "\n")
	section, copies, planAt := "", 0, -1
	for i, line := range lines {
		if strings.TrimSpace(line) == tools.RecordStart && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "## Mr. Code's record") {
			section, copies, planAt = "", copies+1, -1
			continue
		}
		if section == recordPlan {
			continue
		}
		switch strings.TrimSpace(line) {
		case recordNotes, recordLog:
			section = strings.TrimSpace(line)
			continue
		case recordPlan:
			section, planAt = recordPlan, i+1
			continue
		}
		if !strings.HasPrefix(line, "- ") {
			continue
		}
		if section == recordNotes {
			notes = append(notes, line)
		} else if section == recordLog {
			log = append(log, line)
		}
	}
	if planAt >= 0 {
		plan = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.Join(lines[planAt:], "\n")), tools.RecordEnd))
	}
	if copies > 1 {
		notes, log = once(notes), once(log)
	}
	return notes, log, plan
}

func once(lines []string) []string {
	seen := map[string]bool{}
	var kept []string
	for _, line := range lines {
		if !seen[line] {
			seen[line] = true
			kept = append(kept, line)
		}
	}
	return kept
}

// liveNote begins the one note that says where the project stands on its way
// to the people who use it.
const liveNote = "Way to live: "

// writeRecord adds a log line or a note to the record and writes the open
// plan as approved. The owner's rules above the record stay byte for byte.
func (m *model) writeRecord(logLine, note string) {
	if err := m.saveRecord(logLine, note); err != nil {
		m.say("MRCODE.md could not be written: " + err.Error())
	}
}

func (m *model) saveRecord(logLine, note string) error {
	if m.launch || m.root == "" {
		return nil
	}
	recordMu.Lock()
	defer recordMu.Unlock()
	path := filepath.Join(m.root, tools.OwnRules)
	mode := os.FileMode(0644)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("it is not a regular file")
		}
		mode = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	rules, record := tools.SplitRecord(string(data))
	notes, log, _ := recordParts(record)
	if note = strings.Join(strings.Fields(note), " "); note != "" {
		if strings.HasPrefix(note, liveNote) { // where it stands now, not where it stood
			notes = slices.DeleteFunc(notes, func(old string) bool { return strings.HasPrefix(old, "- "+liveNote) })
		}
		notes = append(notes, "- "+note)
	}
	if logLine = strings.Join(strings.Fields(logLine), " "); logLine != "" {
		log = append(log, "- "+time.Now().Format("2006-01-02")+" · "+logLine)
	}
	plan := "None open."
	if text, _, _, ok := m.openPlan(); ok {
		plan = strings.TrimSpace(text)
	}
	var b strings.Builder
	if rules = strings.TrimRight(rules, "\n"); rules != "" {
		b.WriteString(rules + "\n\n")
	}
	b.WriteString(tools.RecordStart + "\n## Mr. Code's record\n\nWritten by Mr. Code. The open plan is locked: it changes only when the owner approves a new plan. Rules for this project go above this record.\n")
	if len(notes) > 0 {
		b.WriteString("\n" + recordNotes + "\n" + strings.Join(notes, "\n") + "\n")
	}
	if len(log) > 0 {
		b.WriteString("\n" + recordLog + "\n" + strings.Join(log, "\n") + "\n")
	}
	b.WriteString("\n" + recordPlan + "\n" + plan + "\n" + tools.RecordEnd + "\n")
	text := b.String()
	if rules != "" {
		rules += "\n\n"
	}
	// The owner's rules stay as they wrote them; the record holds no key.
	text = rules + m.project.Hide(strings.TrimPrefix(text, rules))
	tmp, err := os.CreateTemp(m.root, ".mrcode-record-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.WriteString(text); err == nil {
		err = tmp.Chmod(mode)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	tools.OwnWrite(path)
	return os.Rename(tmp.Name(), path)
}

// recordDrift says when the plan written in MRCODE.md is no longer the one
// the owner approved, once for each different text.
func (m *model) recordDrift() string {
	text, _, _, ok := m.openPlan()
	record := m.readRecord()
	if !ok || record == "" {
		return ""
	}
	_, _, written := recordParts(record)
	if written == strings.TrimSpace(m.project.Hide(text)) || written == m.recordWarned {
		return ""
	}
	m.recordWarned = written
	return "The plan in MRCODE.md was changed outside Mr. Code. The approved plan still holds and is written back. To change it, ask in the chat."
}

// generalRuleAction is the card for saving a rule for every project.
const generalRuleAction = "Save a rule for every project"

// generalRuleTool saves a rule meant for every project in the owner's own
// INSTRUCTIONS.md, on this computer, after their yes.
func (m *model) generalRuleTool() agent.Tool {
	return orchestraTool("save_general_rule", "Keep a rule of the owner's for every project, in their words. They see it and decide.\n- A rule for this project only goes in the rules part of its MRCODE.md.", []string{"rule"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		var args struct{ Rule string }
		if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Rule) == "" {
			return agent.ToolResult{Content: "Send the rule in the owner's words.", IsError: true}, nil
		}
		config, err := os.UserConfigDir()
		if err != nil {
			return agent.ToolResult{}, err
		}
		path := filepath.Join(config, "mrcode", "INSTRUCTIONS.md")
		rule := strings.TrimSpace(args.Rule)
		if m.project == nil || m.project.ApproveCommand == nil {
			return agent.ToolResult{Content: "No one can approve this here. Tell the owner the rule and where it would go.", IsError: true}, nil
		}
		ok, err := m.project.ApproveCommand(ctx, generalRuleAction, fmt.Sprintf("Kept in %s, for every project on this computer:\n%s\n\nA rule for this project only belongs in its MRCODE.md instead.", path, rule))
		if err != nil {
			return agent.ToolResult{}, err
		}
		if !ok {
			return agent.ToolResult{Content: "The owner did not save it.", IsError: true}, nil
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return agent.ToolResult{}, err
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return agent.ToolResult{}, err
		}
		defer f.Close()
		lines := strings.Split(rule, "\n")
		for i := range lines {
			lines[i] = strings.TrimRight(lines[i], " ")
		}
		start := ""
		if had, err := os.ReadFile(path); err == nil && len(had) > 0 && had[len(had)-1] != '\n' {
			start = "\n"
		}
		if _, err := f.WriteString(start + "- " + strings.Join(lines, "\n  ") + "\n"); err != nil {
			return agent.ToolResult{}, err
		}
		return agent.ToolResult{Content: "Saved for every project. It applies from the next message on."}, nil
	})
}
