package main

import (
	"context"
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// In an answer only commands and money stand out; paths and the rest keep
// their own look.
func TestCommandsAndMoneyStandOut(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(before)
	text := "Run /connect then /sessions latest. It cost $1.20 so far; see /Users/me/update and https://x.dev/model."
	marked := markKnown(text)
	if ansi.Strip(marked) != text {
		t.Fatalf("the words changed: %q", ansi.Strip(marked))
	}
	for _, want := range []string{toolStyle.Render("/connect"), toolStyle.Render("/sessions"), successStyle.Render("$1.20")} {
		if !strings.Contains(marked, want) {
			t.Fatalf("%q is not marked in %q", ansi.Strip(want), marked)
		}
	}
	for _, not := range []string{toolStyle.Render("/update"), toolStyle.Render("/model")} {
		if strings.Contains(marked, not) {
			t.Fatalf("a path or address was marked as a command: %q", marked)
		}
	}
}

// The command running in the turn shows as the main shell, beside the ones in
// the background.
func TestFooterCountsTheMainShell(t *testing.T) {
	m := testModel()
	project, err := tools.NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer project.CloseShells()
	m.project = project
	m.busy = true
	m.blocks = append(m.blocks, transcriptBlock{kind: "tool", toolName: "run_command", toolState: "Running"})
	label := func() string {
		var all []string
		for _, l := range m.footerLinks() {
			all = append(all, l.label)
		}
		return strings.Join(all, " | ")
	}
	if got := label(); got != "main shell running" {
		t.Fatalf("main alone: %q", got)
	}
	for range 2 {
		if _, err := project.RunCommand(tools.Background(context.Background()), "sleep 30", 0); err != nil {
			t.Fatal(err)
		}
	}
	if got := label(); got != "main + 2 shells running" {
		t.Fatalf("main and two: %q", got)
	}
	m.busy = false
	if got := label(); got != "2 shells running" {
		t.Fatalf("background only: %q", got)
	}
}

// A long command in a code block folds at the chat's width and loses no
// character; the code's own indent stays.
func TestCodeBlockFoldsWhole(t *testing.T) {
	long := "cd /work/app && node --test test/pricing.test.mjs test/server.test.mjs --reporter spec"
	out := ansi.Strip(renderMarkdown("Run:\n\n```bash\n"+long+"\n    indented()\n```\n\nDone.", 40))
	var code []string
	for _, line := range strings.Split(out, "\n") {
		if ansi.StringWidth(line) > 40 {
			t.Fatalf("row wider than the chat: %q", line)
		}
		if strings.HasPrefix(line, "  ") {
			code = append(code, strings.TrimPrefix(line, "  "))
		}
	}
	if got := strings.Join(strings.Fields(strings.Join(code[:len(code)-1], " ")), " "); got != long {
		t.Fatalf("the command lost characters when it folded:\n%q\n%q", got, long)
	}
	if code[len(code)-1] != "    indented()" {
		t.Fatalf("the code's indent was lost: %q", code[len(code)-1])
	}
}

// The screen is exactly the window's height and no row is wider, idle or
// busy, wide or narrow, with the two-row header and footer.
func TestScreenFitsTheWindow(t *testing.T) {
	m := testModel()
	m.apiStatus, m.modelName = "Connected", "provider/a-model-with-a-long-name"
	m.permissionMode = "trusted"
	m.addBlock("assistant", "Mr. Code", "Run:\n\n```bash\ncd /work/app && node --test test/a.test.mjs test/b.test.mjs --reporter spec\n```")
	for _, busy := range []bool{false, true} {
		for _, w := range []int{200, 120, 80, 60, 40, 24} {
			for _, h := range []int{12, 24, 50} {
				m.busy, m.width, m.height = busy, w, h
				m.refreshTranscript()
				rows := strings.Split(m.View(), "\n")
				if len(rows) != h {
					t.Fatalf("busy=%v %dx%d: %d rows", busy, w, h, len(rows))
				}
				for _, row := range rows {
					if ansi.StringWidth(row) > w {
						t.Fatalf("busy=%v %dx%d: a row is %d wide: %q", busy, w, h, ansi.StringWidth(row), ansi.Strip(row))
					}
				}
			}
		}
	}
}

// A card scrolls with the arrows when nothing is typed and with the wheel
// over it, for terminals that keep PgUp/PgDn for themselves.
func TestACardScrollsWithArrowsAndWheel(t *testing.T) {
	m := testModel()
	m.width, m.height = 100, 30
	m.infoCard = &infoCard{title: "Task list", body: strings.Repeat("line\n", 80)}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.infoCard.offset != 2 {
		t.Fatalf("the arrows did not scroll the card: %d", m.infoCard.offset)
	}
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress, Y: m.height - 4})
	if m.infoCard.offset != 5 {
		t.Fatalf("the wheel over the card did not scroll it: %d", m.infoCard.offset)
	}
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress, Y: m.headerRows()})
	if m.infoCard.offset != 5 {
		t.Fatal("the wheel over the chat moved the card")
	}
	m.input.SetValue("typing")
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.infoCard.offset != 5 {
		t.Fatal("the arrows scrolled the card while typing")
	}
}
