package main

import (
	"fmt"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type tabContext struct {
	messages      []provider.Message
	sessionPath   string
	sessionDigest [32]byte
	inlinePrinted int
	blocks        []transcriptBlock
}

func (m *model) headerRows() int {
	rows := 2
	if m.reading != "" {
		rows++
	}
	if len(m.tabs) > 1 {
		rows++
	}
	return rows
}

func (m *model) saveTabState() {
	if m.tabIndex < 0 || m.tabIndex >= len(m.tabs) {
		return
	}
	m.tabs[m.tabIndex] = tabContext{messages: m.messages, sessionPath: m.sessionPath, sessionDigest: m.sessionDigest, inlinePrinted: m.inlinePrinted, blocks: m.blocks}
}

func (m *model) switchTab(index int) {
	if index < 0 || index >= len(m.tabs) {
		return
	}
	m.saveTabState()
	ctx := m.tabs[index]
	m.messages = ctx.messages
	m.sessionPath, m.sessionDigest = ctx.sessionPath, ctx.sessionDigest
	m.inlinePrinted = ctx.inlinePrinted
	m.transcriptScrolled = false
	m.restoreSessionPlan()
	m.blocks = ctx.blocks
	m.activityFocus = nil
	m.tabIndex = index
	m.refreshTranscript()
	m.status = "Tab " + fmt.Sprintf("%d/%d", index+1, len(m.tabs))
}

func (m *model) newTab() {
	m.saveTabState()
	m.tabs = append(m.tabs, tabContext{})
	m.messages = nil
	m.sessionPath = ""
	m.sessionDigest = [32]byte{}
	m.blocks = nil
	m.inlinePrinted = 0
	m.transcriptScrolled = false
	m.restoreSessionPlan()
	m.tabIndex = len(m.tabs) - 1
	m.refreshTranscript()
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
	ctx := m.tabs[m.tabIndex]
	m.messages = ctx.messages
	m.sessionPath, m.sessionDigest = ctx.sessionPath, ctx.sessionDigest
	m.inlinePrinted = ctx.inlinePrinted
	m.transcriptScrolled = false
	m.restoreSessionPlan()
	m.blocks = ctx.blocks
	m.refreshTranscript()
	m.status = fmt.Sprintf("Tab %d/%d", m.tabIndex+1, len(m.tabs))
}

func (m *model) initTabs() {
	if len(m.tabs) == 0 {
		m.tabs = append(m.tabs, tabContext{})
		m.tabIndex = 0
	}
}
