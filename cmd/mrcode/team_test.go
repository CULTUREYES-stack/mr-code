package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	tea "github.com/charmbracelet/bubbletea"
)

func teamModel(t *testing.T) *model {
	t.Helper()
	m, _ := workerModel(t, workerBlueprint)
	var err error
	if m.client, err = openai.New(openai.Config{BaseURL: "http://127.0.0.1:1", Model: "main"}); err != nil {
		t.Fatal(err)
	}
	m.modelName = "main"
	m.modelCatalog = []openai.Model{{ID: "main"}, {ID: "gpt"}, {ID: "gemini"}, {ID: "qwen"}}
	m.width, m.height = 100, 40
	return m
}

// One advisor can be removed or swapped while the work runs; the other stays.
func TestAdvisorsChangeWhileTheWorkRuns(t *testing.T) {
	m := teamModel(t)
	m.judgeModels = []string{"gpt", "gemini"}
	m.busy, m.working = true, true
	asked := m.judgeModels
	m.runCommand("/advisor swap gpt qwen")
	if !slices.Equal(m.judgeModels, []string{"qwen", "gemini"}) || !slices.Equal(asked, []string{"gpt", "gemini"}) {
		t.Fatalf("after the swap: %v, the question under way: %v", m.judgeModels, asked)
	}
	m.runCommand("/advisor remove qwen")
	if !slices.Equal(m.judgeModels, []string{"gemini"}) {
		t.Fatalf("after the removal: %v", m.judgeModels)
	}
	m.runCommand("/team")
	if m.menu == nil || m.menu.title != "Team" {
		t.Fatal("the team list does not open while the work runs")
	}
}

// Esc leaves every team list and picker, back to the chat.
func TestEscLeavesTheTeamLists(t *testing.T) {
	m := teamModel(t)
	m.judgeModels = []string{"gpt"}
	esc := tea.KeyMsg{Type: tea.KeyEsc}
	for _, command := range []string{"/team", "/advisor", "/orchestra", "/advisor swap gpt"} {
		m.runCommand(command)
		if command != "/team" && m.modelPickerStage != 2 {
			t.Fatalf("%s did not open the model list", command)
		}
		for range 3 {
			m.Update(esc)
		}
		if m.modelPickerStage != 0 || m.menu != nil {
			t.Fatalf("%s: Esc does not lead back to the chat (picker %d, menu %v)", command, m.modelPickerStage, m.menu != nil)
		}
	}
}

func TestWorkAloneSwitchesAtOnce(t *testing.T) {
	m := teamModel(t)
	m.coderModel, m.judgeModels = "qwen", []string{"gpt"}
	m.teamMenu()
	for _, item := range m.menu.items {
		if item.label == "Work alone" {
			m.menu = nil
			item.pick(m)
		}
	}
	if m.coderModel != "" || len(m.judgeModels) != 0 || m.modelPickerStage != 0 {
		t.Fatalf("coder %q, advisors %v, picker %d", m.coderModel, m.judgeModels, m.modelPickerStage)
	}
}

// The cost of each model is kept with the chat, and the owner is told once at
// each amount they chose; nothing stops.
func TestCostOfEachModelAndTheNotice(t *testing.T) {
	kept := spendNotice
	spendNotice = 5
	defer func() { spendNotice = kept }()
	chat := t.TempDir() + "/session-a.json"
	s := &spendMeter{}
	s.follow(chat, "")
	cost := func(v float64) provider.Usage { return provider.Usage{Cost: &v} }
	s.add("gpt", cost(4))
	if said := s.notice(); said != "" {
		t.Fatalf("told too early: %s", said)
	}
	s.add("gemini", cost(2))
	if said := s.notice(); !strings.Contains(said, "$6.00") || !strings.Contains(said, "The work goes on") {
		t.Fatalf("notice: %q", said)
	}
	if s.notice() != "" {
		t.Fatal("told twice")
	}
	again := &spendMeter{}
	again.follow(chat, "")
	if again.byModel("gpt") != 4 || again.byModel("gemini") != 2 || again.notice() != "" {
		t.Fatalf("after opening the chat again: %v", again.models)
	}
	if first := strings.Split(again.perModel(), "\n")[0]; !strings.Contains(first, "gpt") {
		t.Fatalf("the dearest is not first: %s", again.perModel())
	}
}
