package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// The owner picks what the footer shows; the choice is kept for every
// project, and the model and Esc stop always stay.
func TestTheOwnerChoosesTheFooter(t *testing.T) {
	ownSettings(t)
	defer func() { footerShown = map[string]bool{} }()
	m := demoModel()
	m.width, m.height = 160, 30
	m.root = t.TempDir() + "/shop"
	if !strings.Contains(ansi.Strip(m.View()), "/help") {
		t.Fatal("keys hidden by default")
	}
	m.setFooter("keys", false)
	m.setFooter("folder", true)
	view := ansi.Strip(m.View())
	if strings.Contains(view, "/help") || !strings.Contains(view, "shop") {
		t.Fatalf("footer did not follow the choice:\n%s", view)
	}
	for _, part := range footerItems {
		m.setFooter(part.name, false)
	}
	name := m.modelName[strings.LastIndex(m.modelName, "/")+1:]
	m.busy = true
	if view := ansi.Strip(m.View()); !strings.Contains(view, "Esc") || !strings.Contains(view, name) {
		t.Fatalf("the model or Esc left the footer:\n%s", view)
	}
	m.busy = false
	m.setFooter("folder", true)
	m.setFooter("cost", true)
	footerShown = map[string]bool{}
	loadFooter()
	if footerShows("keys") || !footerShows("folder") || !footerShows("cost") {
		t.Fatal("the choice was not kept")
	}
}
