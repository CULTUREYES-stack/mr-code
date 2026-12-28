package main

import (
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// Main's list holds the same names in talk and in work; what the step does not
// have only says what opens it. A tool the owner turned off is not in it.
func TestMainsListStaysTheSame(t *testing.T) {
	ownSettings(t)
	m := testModel()
	m.sessionPath, m.coderModel = "/chats/a.json", "coder"
	turn := func(plan string, names ...string) agent.Agent {
		var list []agent.Tool
		for _, name := range names {
			list = append(list, agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: name}})
		}
		registry, err := agent.NewToolRegistry(list...)
		if err != nil {
			t.Fatal(err)
		}
		work := agent.Agent{Tools: registry, PlanID: plan}
		work.Closed = m.closedTools(&work)
		return work
	}
	all := func(work agent.Agent) int { return len(work.Tools.Specs()) + len(work.Closed) }
	turn("", "propose_plan", "propose_study", "start_work", "write_file")
	work := turn("plan", "propose_plan", "delegate_task")
	talk := turn("", "propose_plan", "propose_study", "start_work", "write_file")
	if all(work) != 5 || all(talk) != 5 {
		t.Fatalf("work %d, talk %d", all(work), all(talk))
	}
	for name, want := range map[string]string{"write_file": "delegate_task hands the task over", "start_work": "running already", "propose_study": "for the talk with the owner"} {
		if !strings.Contains(work.Closed[name].Why, want) {
			t.Errorf("in work, %s: %q", name, work.Closed[name].Why)
		}
	}
	if why := talk.Closed["delegate_task"].Why; !strings.Contains(why, "opens with the work on an approved plan") {
		t.Error(why)
	}
	// The next step of a note, after a yes to a study, does not start the work.
	if why := turn("", "propose_plan", "write_file").Closed["start_work"].Why; !strings.Contains(why, "when the owner asks") {
		t.Error(why)
	}
	// One the owner never allows is gone, not closed.
	m.stateDir = t.TempDir()
	if err := m.saveRules([]approvalRule{{Tool: "write_file", Pattern: "*", Action: "deny"}}); err != nil {
		t.Fatal(err)
	}
	if _, there := turn("plan", "propose_plan", "delegate_task").Closed["write_file"]; there {
		t.Error("a tool never allowed is still named")
	}
	if err := m.saveRules(nil); err != nil {
		t.Fatal(err)
	}
	// Only the tools really there are named, and nothing leaves a hole.
	m.reviewTools = talk.Tools
	if got := m.asksOthers(); len(got) != 1 {
		t.Error(got)
	}
	m.modelCatalog = []openai.Model{{ID: "x"}}
	if got := m.asksOthers(); len(got) != 2 {
		t.Error(got)
	}
	if noLane(" ") != "Name the lane." || noLane("c2") != "No such lane now: c2." || !strings.Contains(ownerWords(nil, ""), "The approved plan holds") {
		t.Error(noLane(" "), noLane("c2"), ownerWords(nil, ""))
	}
	m.guided = true
	if why := turn("", "propose_plan").Closed["write_file"].Why; !strings.Contains(why, "Guided mode") {
		t.Error(why)
	}
	if why := m.whyClosed("git", true); !strings.Contains(why, "The Coder runs it through run_command") {
		t.Error(why)
	}
	if work := turn("", "read_file"); work.Closed != nil {
		t.Error("a turn that only reads got Main's list")
	}
	m.sessionPath = "/chats/b.json"
	if work := turn("", "propose_plan"); len(work.Closed) != 0 {
		t.Error("another chat's tools came along")
	}
}
