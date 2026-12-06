package main

import (
	"fmt"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type tabContext struct {
	messages    []provider.Message
	sessionPath string
	blocks      []transcriptBlock
}

func (m *model) tabCount() int {
	return len(m.tabs)
}

func (m *model) switchTab(index int) {
	if index < 0 || index >= len(m.tabs) {
		return
	}
	if m.tabIndex >= 0 && m.tabIndex < len(m.tabs) {
		m.tabs[m.tabIndex] = tabContext{
			messages:    m.messages,
			sessionPath: m.sessionPath,
			blocks:      m.blocks,
		}
	}
	ctx := m.tabs[index]
	m.messages = ctx.messages
	m.sessionPath = ctx.sessionPath
	m.blocks = ctx.blocks
	m.tabIndex = index
	m.restoreTranscript()
	m.refreshTranscript()
	m.status = "Tab " + fmt.Sprintf("%d/%d", index+1, len(m.tabs))
}

func (m *model) newTab() {
	if m.tabIndex >= 0 && m.tabIndex < len(m.tabs) {
		m.tabs[m.tabIndex] = tabContext{
			messages:    m.messages,
			sessionPath: m.sessionPath,
			blocks:      m.blocks,
		}
	}
	m.tabs = append(m.tabs, tabContext{})
	m.messages = nil
	m.sessionPath = ""
	m.blocks = nil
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
	m.tabs = append(m.tabs[:index], m.tabs[index+1:]...)
	if m.tabIndex >= len(m.tabs) {
		m.tabIndex = len(m.tabs) - 1
	}
	ctx := m.tabs[m.tabIndex]
	m.messages = ctx.messages
	m.sessionPath = ctx.sessionPath
	m.blocks = ctx.blocks
	m.restoreTranscript()
	m.refreshTranscript()
	m.status = fmt.Sprintf("Tab %d/%d", m.tabIndex+1, len(m.tabs))
}

func (m *model) initTabs() {
	if len(m.tabs) == 0 {
		m.tabs = append(m.tabs, tabContext{})
		m.tabIndex = 0
	}
}
