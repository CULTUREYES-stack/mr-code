package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// routes are the owner's words for which company answers, and OpenRouter's.
var routes = []struct{ name, by, detail string }{
	{"balanced", "", "OpenRouter's own mix of price and reliability"},
	{"fastest", "throughput", "writes the most words a second; it can cost more"},
	{"cheapest", "price", "the lowest price; it can be slower"},
	{"quickest", "latency", "starts answering soonest"},
}

func (m *model) routePath() string { return filepath.Join(m.stateDir, "route") }

// loadRoute sets this project's choice, or none.
func (m *model) loadRoute() {
	openai.SetRoute("")
	if m.stateDir == "" {
		return
	}
	data, _ := os.ReadFile(m.routePath())
	for _, r := range routes {
		if r.name == strings.TrimSpace(string(data)) {
			openai.SetRoute(r.by)
		}
	}
}

// routeName is the choice in the owner's words.
func routeName() string {
	for _, r := range routes {
		if r.by == openai.CurrentRoute() {
			return r.name
		}
	}
	return routes[0].name
}

// setRoute keeps the choice for this project and uses it from the next request.
func (m *model) setRoute(name string) string {
	if m.stateDir == "" {
		return "No project is open: this is kept per project."
	}
	at := slices.IndexFunc(routes, func(r struct{ name, by, detail string }) bool { return r.name == name })
	if at < 0 {
		return "Choose balanced, fastest, cheapest or quickest."
	}
	if routes[at].by == "" {
		if err := os.Remove(m.routePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "Not saved: " + err.Error()
		}
	} else if err := os.WriteFile(m.routePath(), []byte(name), 0600); err != nil {
		return "Not saved: " + err.Error()
	}
	openai.SetRoute(routes[at].by)
	said := "Company: " + name + " in this project, " + routes[at].detail + ". It counts from the next request."
	if m.baseURL != openRouterURL {
		said += " Only OpenRouter offers this choice, so nothing changes at " + hostOf(m.baseURL) + "."
	}
	return said
}

// handleRoute sets the choice, or lists what there is.
func (m *model) handleRoute(name string) tea.Cmd {
	if name != "" || m.stateDir == "" {
		m.addBlock("notice", "Company", m.setRoute(name))
		return nil
	}
	var items []menuItem
	for _, r := range routes {
		items = append(items, menuItem{label: fmt.Sprintf("%-8s", r.name), detail: r.detail, current: openai.CurrentRoute() == r.by, pick: func(m *model) tea.Cmd {
			m.addBlock("notice", "Company", m.setRoute(r.name))
			return nil
		}})
	}
	m.openMenu("Which company answers · OpenRouter only", items)
	return nil
}
