package main

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// runTaskCommand handles the commands that begin a piece of work: /work, /goal,
// /discuss and /plan. One function, because they differ only in what the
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
			m.specSelfOpened = time.Time{}
			m.approvalOffset = 0
		}
		return m, nil
	}
	if command == "plan" {
		switch part := strings.TrimSpace(strings.TrimPrefix(text, "/plan")); part {
		case "study", "design":
			body := m.beginText(part + ".md")
			if body == "" {
				body = "None is approved yet. Say what you want to build and Mr. Code starts with you."
			}
			m.addBlock("notice", beginParts[part].title, body)
			return m, nil
		case "cancel":
			if m.busy || m.working {
				m.waitsForWork(command)
				return m, nil
			}
			title, said := m.cancelStart()
			m.addBlock("notice", title, said)
			return m, nil
		case "skip":
			card, waiting := m.waitingBegin()
			if waiting && card.Next && card.Kind == "design" && !m.busy && !m.working {
				// The study and the choice stay: only the design is skipped.
				m.dropNextPlan()
				waiting = false
			}
			if m.busy || m.working {
				m.waitsForWork(command)
			} else if waiting && (card.Next || card.Replaces != "") {
				said := "The open plan stays as it was. Say continue, or type /work."
				aside := m.setAside
				if card.Next {
					aside = m.setNextAside
				}
				if err := aside(); err != nil {
					said = err.Error()
				}
				m.addBlock("notice", card.waits()+" is set aside", said)
			} else if stage := m.beginStage(); stage == "" && m.nextWay() != judgedWay {
				m.addBlock("notice", "Plan", "There is nothing to skip: the way to the plan is open.")
			} else if err := m.skipBegin("The owner chose to go straight to the plan."); err != nil {
				m.addBlock("notice", "Plan", err.Error())
			} else {
				m.specCard, m.draftReady, m.specReview = nil, false, false
				said := "No study and no design this time. Say what you want and Mr. Code sends the plan."
				if _, _, _, open := m.openPlan(); open {
					said += " Once you approve it, it takes the place of the open one; until then nothing of that changes."
				}
				m.addBlock("notice", "Straight to the plan", said)
			}
			return m, nil
		}
	}
	if m.busy || m.working {
		m.waitsForWork(command)
		if strings.TrimSpace(strings.TrimPrefix(text, "/"+command)) != "" {
			m.addBlock("notice", "Your words are kept", m.giveBack(text))
		}
		return m, nil
	}
	if m.noModel() {
		m.addBlock("notice", "Connect a model first", "/"+command+" needs a model: /connect, then /model.")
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
			m.addBlock("notice", "Planning", "Type /plan followed by what you want to build, or just say it.\nMr. Code says back what he understood, studies it and talks it through. Then you choose the plan it needs: full, a fix, or open. You approve each piece in its card.\n/plan review opens what waits for you · /plan study and /plan design show what you approved · /plan skip goes straight to the plan · /plan cancel throws away what is not approved yet.")
		case "discuss":
			m.addBlock("notice", "Discuss", "Use /discuss followed by what you want to talk about.\nMr. Code will investigate using read-only tools and explain tradeoffs.")
		case "work":
			return m, m.startWork("")
		default:
			m.addBlock("notice", "Command", "Use /"+command+" followed by your request.")
		}
		return m, nil
	}

	if command == "work" {
		m.addBlock("user", "You", prompt)
		return m, m.startWork(prompt)
	}
	if command == "plan" {
		m.addBlock("notice", "Planning", m.planningLine())
	}
	m.busy = true
	m.status = "Waiting for model · Esc cancels"
	// Show what the owner meant, not the command they typed.
	m.addBlock("user", "You", prompt)
	m.ownerAnswers()
	return m, m.runTurn(prompt, command)
}
