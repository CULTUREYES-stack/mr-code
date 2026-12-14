package main

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// runTaskCommand handles the commands that begin a piece of work: /work, /goal,
// /discuss, /plan and /btw. One function, because they differ only in what the
// model is told to do — not in how the turn runs.
func (m *model) runTaskCommand(command, text string) (*model, tea.Cmd) {
	if command == "plan" && strings.TrimSpace(strings.TrimPrefix(text, "/plan")) == "review" {
		if m.busy {
			m.addBlock("notice", "Plan", "Review is available for an unlocked draft when the current turn finishes.")
		} else if card, err := m.buildSpecCard(); err != nil {
			m.addBlock("notice", "Plan", err.Error())
		} else {
			m.specCard = &card
			m.draftReady, m.specReview = true, true
			m.approvalOffset = 0
		}
		return m, nil
	}
	if m.busy || m.client == nil || m.checking || m.modelName == "" || (m.baseURL == openRouterURL && m.apiKey == "") {
		m.status = "Connect a model and finish the current turn first"
		return m, nil
	}
	prompt := strings.TrimSpace(strings.TrimPrefix(text, "/"+command))

	// /goal is decided once, here, instead of being rewritten later.
	switch {
	case command == "goal" && m.blueprintLocked:
		command = "work"
	case command == "goal":
		command = "plan"
	}

	// A bare command explains itself rather than starting a turn with nothing.
	if command == "work" && m.planReviewReady() && !m.blueprintLocked {
		m.addBlock("notice", "Plan", "This conversation has an unapproved draft. Use /plan review, or resume the conversation for the approved plan.")
		return m, nil
	}
	if prompt == "" {
		switch command {
		case "plan":
			m.addBlock("notice", "Planning", "Type /plan followed by what you want to build.\nMr. Code will draft requirements, design, and acceptance checks.\nEach check reads: - [ ] **1** name, then needs, touches, scope and check.\nWhen ready, use /plan review to review and lock the draft.")
		case "discuss":
			m.addBlock("notice", "Discuss", "Use /discuss followed by what you want to talk about.\nMr. Code will investigate using read-only tools and explain tradeoffs.")
		case "work":
			if m.blueprintLocked {
				// A bare /work starts the worker: it drives every open task in
				// order without asking between them, and the owner can keep talking.
				return m, m.startWorker()
			}
			m.addBlock("notice", "Work", "No blueprint is locked. Use /plan to draft one, review it, then approve it.\nThen use /work to build it.")
		default:
			m.addBlock("notice", "Command", "Use /"+command+" followed by your request.")
		}
		return m, nil
	}

	if command == "plan" {
		m.addBlock("notice", "Planning", "Reading the project, then drafting the spec with requirements and checks…")
	}
	m.busy = true
	m.status = "Waiting for model · Esc cancels"
	// Show what the owner meant, not the command they typed.
	m.addBlock("user", "You", prompt)
	return m, m.runTurn(prompt, command)
}
