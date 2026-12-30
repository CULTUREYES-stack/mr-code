package main

import (
	"fmt"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type tabContext struct {
	messages      []provider.Message
	sessionPath   string
	sessionDigest sessionMark
	inlinePrinted int
	blocks        []transcriptBlock
	notes         []string
}

func (m *model) headerRows() int {
	// Two rows and the line under them.
	rows := 3
	if m.reading != "" {
		rows++
	}
	if len(m.tabs) > 1 {
		rows++
	}
	return rows
}

// parkShellNotes keeps what ended in the background for the chat that is
// being left, so another chat never receives it.
func (m *model) parkShellNotes() {
	if len(m.shellNotes) == 0 || m.sessionPath == "" {
		return
	}
	if m.chatNotes == nil {
		m.chatNotes = map[string][]string{}
	}
	m.chatNotes[m.sessionPath] = append(m.chatNotes[m.sessionPath], m.shellNotes...)
	m.shellNotes = nil
}

func (m *model) saveTabState() {
	m.parkShellNotes()
	if m.tabIndex < 0 || m.tabIndex >= len(m.tabs) {
		return
	}
	m.tabs[m.tabIndex] = tabContext{messages: m.messages, sessionPath: m.sessionPath, sessionDigest: m.sessionDigest, inlinePrinted: m.inlinePrinted, blocks: m.blocks, notes: m.shellNotes}
	m.shellNotes = nil
}

// showTab brings back the chat of the tab the owner is on.
func (m *model) showTab() {
	m.closeSide()
	ctx := m.tabs[m.tabIndex]
	m.messages = ctx.messages
	m.sessionPath, m.sessionDigest = ctx.sessionPath, ctx.sessionDigest
	m.inlinePrinted, m.shellNotes = ctx.inlinePrinted, ctx.notes
	m.transcriptScrolled = false
	m.restoreSessionPlan()
	m.blocks = ctx.blocks
	m.activityFocus = nil
	m.refreshTranscript()
}

func (m *model) switchTab(index int) {
	if index < 0 || index >= len(m.tabs) {
		return
	}
	m.saveTabState()
	m.tabIndex = index
	m.showTab()
	m.status = "Tab " + fmt.Sprintf("%d/%d", index+1, len(m.tabs))
}

func (m *model) newTab() {
	m.saveTabState()
	m.tabs = append(m.tabs, tabContext{})
	m.tabIndex = len(m.tabs) - 1
	m.newConversation()
	m.status = fmt.Sprintf("New tab %d/%d", m.tabIndex+1, len(m.tabs))
}

func (m *model) closeTab(index int) {
	if len(m.tabs) <= 1 {
		return
	}
	if index < 0 || index >= len(m.tabs) {
		index = m.tabIndex
	}
	m.saveTabState()
	m.tabs = append(m.tabs[:index], m.tabs[index+1:]...)
	if index < m.tabIndex {
		m.tabIndex--
	}
	if m.tabIndex >= len(m.tabs) {
		m.tabIndex = len(m.tabs) - 1
	}
	m.showTab()
	m.status = fmt.Sprintf("Tab %d/%d", m.tabIndex+1, len(m.tabs))
}

func (m *model) initTabs() {
	if len(m.tabs) == 0 {
		m.tabs = append(m.tabs, tabContext{})
		m.tabIndex = 0
	}
}

// newConversation starts an empty conversation in the same project, the one
// way /clear and a new tab both do it: the last conversation stays saved, and
// the project's open plan is shown again, never carried silently.
func (m *model) newConversation() {
	m.parkShellNotes()
	m.shellNotes = nil // An unsaved chat takes its notes with it.
	m.closeSide()
	m.newChatTalks("")
	m.messages, m.sessionPath, m.sessionDigest = nil, "", sessionMark{}
	m.blocks, m.inlinePrinted, m.transcriptScrolled = nil, 0, false
	m.restoreSessionPlan()
	m.refreshTranscript()
}
