package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	tea "github.com/charmbracelet/bubbletea"
)

const sampleStudy = `# Days for my mother
## What you want
A page that says today's day out loud.
## The people who will use it
One woman of 80, alone at home.
## Their pains, and how each is solved
- She mixes up the days: the day fills the screen and is spoken.
## Similar products
- A day clock, https://example.com/clock: silent.
## What the services already give
- The browser already speaks text.
## Versions today
- None, plain HTML.
## Still open for you
- Which voice does she like?`

const sampleDesign = `# Days for my mother
## People and their way through
- She opens S1. Her son sets it up in S2.
## Screens
- **S1** Today: the day, very large.
  states: loading, no sound
- **S2** Setup: choose the voice.
  states: first time, saved
## Languages and reading
Arabic and English.
## Look
Black on white.
## Behind the screens
Nothing is stored online.
## How you will see it running
Open index.html.`

func callTool(t *testing.T, tool agent.Tool, args map[string]string) agent.ToolResult {
	t.Helper()
	raw, _ := json.Marshal(args)
	result, err := tool.Call(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// New work is understood, said back, studied and designed, each with the
// owner's yes, before a plan can be sent. What was agreed rides every turn and
// is filed when the work closes.
func TestNewWorkIsStudiedAndDesignedBeforeItIsPlanned(t *testing.T) {
	m, _ := workerModel(t, "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	spoken, sent := 1, ""
	begin := m.proposeBeginTools(func() int { return spoken }, func(kind string) { sent = kind })
	study, design, plan := begin[0], begin[1], m.proposePlanTool(func(int) {})
	refused := func(tool agent.Tool, args map[string]string, want string) {
		t.Helper()
		if got := callTool(t, tool, args); !got.IsError || !strings.Contains(got.Content, want) {
			t.Fatalf("want a refusal with %q, got %+v", want, got)
		}
	}
	refused(plan, map[string]string{"plan": sampleDraft}, "has not approved a study")
	refused(study, map[string]string{"text": sampleStudy}, "has not heard you yet")
	spoken = 2
	refused(study, map[string]string{"text": strings.Replace(sampleStudy, "## Versions today\n- None, plain HTML.", "", 1)}, "Versions today")
	refused(study, map[string]string{"text": strings.Replace(sampleStudy, "- None, plain HTML.", "- React 18", 1)}, "names no source")
	refused(design, map[string]string{"text": sampleDesign}, "has not approved a study")

	if got := callTool(t, study, map[string]string{"text": sampleStudy}); got.IsError || sent != "study" {
		t.Fatalf("%+v %q", got, sent)
	}
	refused(plan, map[string]string{"plan": sampleDraft, "straight": "small"}, "has not answered")
	m.width, m.height = 100, 60
	m.Update(turnDoneMsg{taskStatus: "Study ready. " + waitsForYes})
	view := m.View()
	for _, want := range []string{"Days for my mother", "She mixes up the days", "Yes, go on to the map and design", "Yes, and go straight to the plan", "Not yet, keep talking"} {
		if !strings.Contains(view, want) {
			t.Fatalf("the study card lacks %q:\n%s", want, view)
		}
	}
	m.specSelfOpened = m.specSelfOpened.Add(-cardGrace)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	if m.beginStage() != "design" {
		t.Fatalf("the owner's yes did not move on: %q", m.beginStage())
	}
	refused(plan, map[string]string{"plan": sampleDraft}, "has not approved a design")
	refused(design, map[string]string{"text": strings.Replace(sampleDesign, "  states: first time, saved\n", "", 1)}, "S2 has no")
	if got := callTool(t, design, map[string]string{"text": sampleDesign}); got.IsError {
		t.Fatal(got.Content)
	}
	card, waiting := m.waitingDraft()
	if !waiting || card.Kind != "design" {
		t.Fatalf("%+v", card)
	}
	m.specCard, m.draftReady, m.busy = &card, true, false
	m.approvePlanCard(false)

	refused(plan, map[string]string{"plan": sampleDraft}, "S1, S2")
	whole := strings.NewReplacer("print the days", "print the days (S1)", "- Time zones", "- S2 waits for the next plan.\n- Time zones").Replace(sampleDraft)
	if got := callTool(t, plan, map[string]string{"plan": whole}); got.IsError {
		t.Fatal(got.Content)
	}
	if err := m.approveSpec([]byte(whole)); err != nil {
		t.Fatal(err)
	}
	note, _, err := m.turnInstructions(context.Background(), nil, true)
	if err != nil || !strings.Contains(note, "She mixes up the days") || !strings.Contains(note, "**S2** Setup") {
		t.Fatalf("work does not carry the study and the design: %v", err)
	}
	if err := m.closePlan("test"); err != nil {
		t.Fatal(err)
	}
	if m.beginStage() != "study" || !strings.Contains(m.beginNote(), "work before this") {
		t.Fatalf("the next work should begin anew on the old study: %q", m.beginStage())
	}
}

// Only the owner lets new work go without a study. A small change says on its
// own card that nobody studied it, and the owner can send it back.
func TestOnlyTheOwnerSkipsTheStudy(t *testing.T) {
	m, root := workerModel(t, "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	plan := m.proposePlanTool(func(int) {})
	args := map[string]string{"plan": sampleDraft, "straight": "two small tasks"}
	if got := callTool(t, plan, args); got.IsError {
		t.Fatal(got.Content)
	}
	card, _ := m.waitingPlan()
	m.specCard, m.draftReady = &card, true
	if view := strings.Join(m.specCardView(card, 100), "\n"); !strings.Contains(view, "No study, no design") || !strings.Contains(view, "study and design it with me first") {
		t.Fatal(view)
	}
	m.studyFirst()
	if _, waiting := m.waitingDraft(); waiting || m.beginStage() != "study" {
		t.Fatal("the plan was not set aside")
	}

	// In an empty folder it is something new, so the owner is asked.
	if err := os.Remove(filepath.Join(root, "a.txt")); err != nil {
		t.Fatal(err)
	}
	answer, asked := false, 0
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) {
		asked++
		if action != straightAction {
			t.Fatalf("asked about %q", action)
		}
		return answer, nil
	}
	if got := callTool(t, plan, args); !got.IsError || asked != 1 {
		t.Fatalf("%+v asked=%d", got, asked)
	}
	answer = true
	if got := callTool(t, plan, args); got.IsError || m.beginText("skipped") == "" {
		t.Fatalf("%+v", got)
	}
	m.permissionMode = "trusted"
	if m.modeAllows(straightAction, "") {
		t.Fatal("a permission level answered for the owner")
	}
}

func TestOwnerSpokeCountsOnlyTheOwner(t *testing.T) {
	history := []provider.Message{{Role: "user", Content: "hi"}, {Role: "assistant", Content: "hello"}, {Role: "user", Note: true, Content: "note"}}
	if n := ownerSpoke(history, agent.NotePrefix+"go on"); n != 1 {
		t.Fatal(n)
	}
	if n := ownerSpoke(history, "a clock for my mother"); n != 2 {
		t.Fatal(n)
	}
}
