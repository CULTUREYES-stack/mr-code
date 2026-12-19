package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// /status, /usage and /state open one card with a tab each, beside the
// conversation: nothing is added to the chat, and the arrows switch tabs.
func TestStatusUsageAndStateOpenOneCardOffTheChat(t *testing.T) {
	m := testModel()
	before := len(m.blocks)
	for want, command := range []string{"/status", "/usage", "/state"} {
		m.runCommand(command)
		if m.infoCard == nil || !m.infoCard.tabbed || m.infoCard.tab != want || len(m.blocks) != before {
			t.Fatalf("%s: card %+v, %d blocks added", command, m.infoCard, len(m.blocks)-before)
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if m.infoCard.tab != 0 || !strings.Contains(strings.Join(m.cardView(80), "\n"), "Model") {
		t.Fatalf("right from State did not come back to Status: %+v", m.infoCard)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	if m.infoCard.tab != 2 {
		t.Fatalf("left from Status did not go to State: %d", m.infoCard.tab)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.infoCard != nil || len(m.blocks) != before {
		t.Fatal("Esc did not close the card, or it left something in the chat")
	}
}

// The meters read the share and the counts read in thousands.
func TestCardMetersAndCounts(t *testing.T) {
	if got := ansi.Strip(meter(0.76)); !strings.Contains(got, "76%") || strings.Count(got, "█") != 12 {
		t.Fatalf("meter: %q", got)
	}
	if thousands(412345) != "412,345" || thousands(999) != "999" || thousands(-1234) != "-1,234" {
		t.Fatalf("thousands: %s %s %s", thousands(412345), thousands(999), thousands(-1234))
	}
}
