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
)

// open_project opens a real folder, never a launch folder, makes a new one
// only inside home and only with the owner's yes, and ends the turn.
func TestOpenProjectNamesARealFolderAndEndsTheTurn(t *testing.T) {
	home := t.TempDir()
	useHome(t.Setenv, home)
	if err := os.Mkdir(filepath.Join(home, "shop"), 0o700); err != nil {
		t.Fatal(err)
	}
	answer, opened := false, ""
	tool := openProjectTool(home, home, func(_ context.Context, action, detail string) (bool, error) {
		return answer, nil
	}, func(path string, _ bool) { opened = path })
	call := func(args string) agent.ToolResult {
		result, err := tool.Call(context.Background(), json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if r := call(`{"path":"shop"}`); r.IsError || !r.EndTurn || filepath.Base(opened) != "shop" {
		t.Fatalf("opening a project: %+v opened=%q", r, opened)
	}
	if r := call(`{"path":"shpo"}`); !r.IsError {
		t.Fatalf("a missing folder opened: %+v", r)
	}
	if r := call(`{"path":"new-app","create":true}`); !r.IsError {
		t.Fatal("a folder was created without the owner's yes")
	}
	answer = true
	if r := call(`{"path":"new-app","create":true}`); r.IsError {
		t.Fatalf("a new project folder was not created: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(home, "new-app")); err != nil {
		t.Fatal("the new project folder does not exist")
	}
	outside := filepath.Join(t.TempDir(), "elsewhere")
	if r := call(`{"path":"` + filepath.ToSlash(outside) + `","create":true}`); !r.IsError {
		t.Fatal("a folder was created outside the home folder")
	}
	for _, path := range []string{"/", filepath.Dir(home)} {
		if r := call(`{"path":"` + filepath.ToSlash(path) + `"}`); !r.IsError {
			t.Fatalf("%s was opened as a project", path)
		}
	}
}

// The whole join: the tool names the folder, the turn ends, Mr. Code quits
// to reopen in that project with the same conversation.
func TestOpeningAProjectMovesTheConversation(t *testing.T) {
	useHome(t.Setenv, t.TempDir())
	project, _ := filepath.EvalSymlinks(t.TempDir())
	m := testModel()
	m.launch, m.stateDir = true, t.TempDir()
	m.messages = []provider.Message{{Role: "user", Content: "open the shop"}}
	if err := m.saveSession(m.messages); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(m.sessionPath+".draft.md", []byte("draft"), 0o600)
	tool := openProjectTool(filepath.Dir(project), filepath.Dir(project), nil, func(path string, _ bool) { m.openAfterTurn = path })
	raw, _ := json.Marshal(map[string]string{"path": project})
	if r, _ := tool.Call(context.Background(), raw); r.IsError {
		t.Fatal(r.Content)
	}
	_, cmd := m.Update(turnDoneMsg{})
	if cmd == nil || m.nextProject != project || m.openSession == "" {
		t.Fatalf("did not switch: next=%q session=%q", m.nextProject, m.openSession)
	}
	dir, _ := sessionDir(project)
	if _, err := os.Stat(filepath.Join(dir, m.openSession+".json.draft.md")); err != nil {
		t.Fatal("the draft did not move with the conversation")
	}
}

// The conversation moves into the project's storage; the home folder keeps
// no copy of it.
func TestConversationMovesIntoTheOpenedProject(t *testing.T) {
	useHome(t.Setenv, t.TempDir())
	m := testModel()
	m.stateDir = t.TempDir()
	m.messages = []provider.Message{{Role: "user", Content: "fix the shop checkout"}}
	if err := m.saveSession(m.messages); err != nil {
		t.Fatal(err)
	}
	homeSession := m.sessionPath
	project := t.TempDir()
	name, err := m.carryToProject(project, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(homeSession); !os.IsNotExist(err) {
		t.Fatal("the home folder kept the conversation")
	}
	dir, _ := sessionDir(project)
	data, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err != nil || !strings.Contains(string(data), "fix the shop checkout") {
		t.Fatalf("the project did not receive the conversation: %v %s", err, data)
	}
}

// Asked to pick up earlier work, the project's latest conversation goes on,
// with what was said at home added after it.
func TestOpeningToContinueKeepsTheEarlierConversation(t *testing.T) {
	useHome(t.Setenv, t.TempDir())
	project := t.TempDir()
	there := testModel()
	there.stateDir, _ = sessionDir(project)
	if err := there.saveSession([]provider.Message{{Role: "user", Content: "build the farm screen"}}); err != nil {
		t.Fatal(err)
	}
	earlier := strings.TrimSuffix(filepath.Base(there.sessionPath), ".json")
	m := testModel()
	m.stateDir = t.TempDir()
	m.messages = []provider.Message{{Role: "user", Content: "resume the farm work"}}
	name, err := m.carryToProject(project, true)
	if err != nil || name != earlier {
		t.Fatalf("opened %s, want the earlier conversation %s: %v", name, earlier, err)
	}
	data, _ := os.ReadFile(there.sessionPath)
	if !strings.Contains(string(data), "build the farm screen") || !strings.Contains(string(data), "resume the farm work") {
		t.Fatalf("the conversation did not go on: %s", data)
	}
}

// Started in the home folder, no plan can be approved there.
func TestNoPlanIsApprovedInTheHomeFolder(t *testing.T) {
	m := testModel()
	m.launch = true
	m.stateDir = t.TempDir()
	if err := m.approveSpec([]byte("- [ ] **1** a\n      check: true\n")); err == nil {
		t.Fatal("a plan was approved in the home folder")
	}
	if _, err := os.Stat(filepath.Join(m.stateDir, "blueprint.md")); !os.IsNotExist(err) {
		t.Fatal("a blueprint was saved for the home folder")
	}
}
