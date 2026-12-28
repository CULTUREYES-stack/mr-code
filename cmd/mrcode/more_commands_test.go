package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// /export writes the chat's words and steps to the file named; /hooks says
// which moments have a hook.
func TestExportAndHooks(t *testing.T) {
	m := testModel()
	m.root = t.TempDir()
	m.addBlock("user", "You", "fix the receipts")
	m.addBlock("assistant", "Mr. Code", "Done: receipts add up.")
	out := filepath.Join(t.TempDir(), "chat.md")
	if said := m.exportChat(out); !strings.HasPrefix(said, "Saved: ") {
		t.Fatal(said)
	}
	data, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(data), "fix the receipts") || !strings.Contains(string(data), "receipts add up") {
		t.Fatalf("export lost the chat: %v %s", err, data)
	}
	if said := m.exportChat(out); !strings.HasPrefix(said, "Not saved") {
		t.Fatalf("export replaced a file: %q", said)
	}
	if err := os.MkdirAll(filepath.Join(m.root, ".mrcode", "hooks"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.root, ".mrcode", "hooks", "stop"), []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	text := m.hooksText()
	if !strings.Contains(text, "stop     set · does not run: the project's own files are not in use") || !strings.Contains(text, "start    not set") {
		t.Fatalf("hooks list is wrong:\n%s", text)
	}
}

// /effort is kept for every project and can be given back to each model;
// /add-dir lets a folder be read without asking; /loop needs a time and words.
func TestEffortAddDirAndLoop(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	defer openai.SetEffort("")
	if said := m.setEffort("turbo"); openai.CurrentEffort() != "" || !strings.Contains(said, "Choose") {
		t.Fatalf("a level a provider refuses was taken: %q", said)
	}
	if said := m.setEffort("high"); openai.CurrentEffort() != "high" || !strings.Contains(said, "in this project") {
		t.Fatalf("effort not set: %q", said)
	}
	openai.SetEffort("")
	m.loadEffort()
	if openai.CurrentEffort() != "high" {
		t.Fatal("effort was not kept for the project")
	}
	other := testModel()
	other.stateDir = t.TempDir()
	other.loadEffort()
	if openai.CurrentEffort() != "" {
		t.Fatal("another project took this project's effort")
	}
	m.setEffort("default")
	m.loadEffort()
	if openai.CurrentEffort() != "" {
		t.Fatal("default did not give effort back to the model")
	}
	project, err := tools.NewProject(m.root, func(context.Context, string, string) (bool, error) { return false, nil })
	if err != nil {
		t.Fatal(err)
	}
	m.project = project
	folder := t.TempDir()
	if said := m.handleAddDir(folder); !strings.HasPrefix(said, "Added") || !project.Added(filepath.Join(folder, "a.txt")) {
		t.Fatalf("folder not added: %q", said)
	}
	if project.Added(filepath.Join(t.TempDir(), "b.txt")) {
		t.Fatal("a folder not added reads without asking")
	}
	m.handleAddDir("remove " + folder)
	if project.Added(filepath.Join(folder, "a.txt")) {
		t.Fatal("a removed folder still reads without asking")
	}

	if cmd := m.handleLoop("5m"); cmd != nil || m.loopPrompt != "" {
		t.Fatal("a loop without words started")
	}
	if cmd := m.handleLoop("check the deploy"); cmd != nil || m.loopPrompt != "" {
		t.Fatal("a loop without a time started")
	}
	if cmd := m.handleLoop("5m check the deploy"); cmd == nil || m.loopPrompt != "check the deploy" || m.loopEvery != 5*time.Minute {
		t.Fatal("the loop did not start")
	}
	m.sessionPath = "another chat"
	if m.loopTick(loopTickMsg{m.loopGen}) != nil || m.loopPrompt != "" {
		t.Fatal("the loop went on in another chat")
	}
	m.sessionPath = ""
	m.handleLoop("5m check the deploy")
	gen := m.loopGen
	m.handleLoop("stop")
	if m.loopTick(loopTickMsg{gen}) != nil {
		t.Fatal("a stopped loop sent again")
	}
}

// Choosing a model that thinks offers its effort; one that does not gives
// the effort back to the model.
func TestEffortComesWithTheModel(t *testing.T) {
	defer openai.SetEffort("")
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	own := openai.Model{ID: "x/thinker", Reasoning: &openai.Reasoning{Listed: true, Efforts: []string{"max", "high", "low"}, Default: "max"}}
	m.effortMenu(own)
	if m.menu == nil || !strings.Contains(m.menu.title, "its own levels") {
		t.Fatal("no effort choice for a model with its own levels")
	}
	var labels []string
	for _, item := range m.menu.items {
		labels = append(labels, item.label)
	}
	if strings.Join(strings.Fields(strings.Join(labels, " ")), ",") != "default,own,low,high,max" || m.menu.items[1].detail != "the model's own, always: max" {
		t.Fatalf("not the model's own levels: %v %q", labels, m.menu.items[0].detail)
	}
	m.menu.items[4].pick(&m)
	if openai.CurrentEffort() != "max" {
		t.Fatal("the chosen effort was not set")
	}
	// A model that does not take the level set gives it back to the model.
	m.menu = nil
	m.effortMenu(openai.Model{ID: "x/other", Reasoning: &openai.Reasoning{Listed: true, Efforts: []string{"high", "low"}}})
	if openai.CurrentEffort() != "" || m.menu == nil {
		t.Fatal("a level the model does not take was kept")
	}
	// A model with no choice of effort shows none.
	m.menu = nil
	m.effortMenu(openai.Model{ID: "x/plain", Supports: []string{"tools"}})
	if m.menu != nil {
		t.Fatal("a model with no choice of effort was offered one")
	}
	// A provider whose list says nothing: the levels its docs name.
	m.baseURL = "https://api.together.ai/v1"
	m.effortMenu(openai.Model{ID: "x/silent"})
	if m.menu == nil || len(m.menu.items) != 5 || !strings.Contains(m.menu.title, "the usual levels") {
		t.Fatalf("a silent provider's levels: %+v", m.menu)
	}
}

// A loop begun before the chat's first save goes on in that chat, and says so
// when another chat ends it.
func TestALoopStaysWithItsNewChat(t *testing.T) {
	m, _ := workerModel(t, "")
	m.sessionPath = ""
	m.handleLoop("5m check the deploy")
	if err := m.saveSession([]provider.Message{{Role: "user", Content: "hello"}}); err != nil {
		t.Fatal(err)
	}
	m.busy = true
	if m.loopTick(loopTickMsg{m.loopGen}) == nil || m.loopPrompt == "" {
		t.Fatal("the loop ended with the chat's first save")
	}
	m.sessionPath = "another.json"
	if m.loopTick(loopTickMsg{m.loopGen}) != nil || !strings.Contains(m.blocks[len(m.blocks)-1].body, "check the deploy") {
		t.Fatal("it ended in silence")
	}
}
