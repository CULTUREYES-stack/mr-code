package main

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// While work runs, what a command shows opens in its own card above the
// input instead of the conversation, so the work is never interrupted and
// its conversation stays its own. Esc closes the card; PgUp/PgDn scroll it.
type infoCard struct {
	title, body string
	offset      int
}

// runCommand runs a typed or picked command. During work its notes go to
// the card; when Mr. Code is idle they go into the conversation as before.
func (m *model) runCommand(text string) (*model, tea.Cmd) {
	if !strings.HasPrefix(text, "/") {
		return nil, nil
	}
	m.cardMode = m.busy || m.working
	defer func() {
		if m.cardMode {
			// A setting the command changed shows at once.
			m.refreshTranscript()
		}
		m.cardMode = false
	}()
	return m.runCommandNow(text)
}

// showCard puts a note in the card; a second note in the same command is
// added under the first.
func (m *model) showCard(title, body string) {
	if m.infoCard != nil && m.cardMode && m.infoCard.title != title {
		m.infoCard.body += "\n\n" + accentBold.Render(title) + "\n" + body
		return
	}
	m.infoCard = &infoCard{title: title, body: body}
}

// waitsForWork says, in the card, why a command that changes what the work
// is using does not run while it runs, and what to do.
func (m *model) waitsForWork(command string) {
	m.addBlock("notice", "/"+command+" waits for the work", "/"+command+" changes what the running work is using, so it does not run in the middle of it. Esc stops the work; then /"+command+" runs at once. Everything that only shows something works while the work runs.")
}

func (m *model) cardView(width int) []string {
	c := m.infoCard
	lines := strings.Split(wrapANSI(c.body, max(1, width-6)), "\n")
	room := max(3, m.height/2-4)
	c.offset = min(c.offset, max(0, len(lines)-room))
	end := min(len(lines), c.offset+room)
	foot := "Esc closes"
	if len(lines) > room {
		foot = fmt.Sprintf("lines %d–%d of %d · PgUp/PgDn · Esc closes", c.offset+1, end, len(lines))
	}
	body := append([]string{accentBold.Render(c.title)}, lines[c.offset:end]...)
	body = append(body, dimStyle.Render(foot))
	return strings.Split(screenBox(strings.Join(body, "\n"), width, colFaint), "\n")
}
