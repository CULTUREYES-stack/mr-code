package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

func TestOtherFoldersAndTheWebFollowThePermissionLevel(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	other := t.TempDir()
	look := "Folder: " + other
	change := "Path: " + filepath.Join(other, "a.txt") + "\n" + tools.OutsideLine + other + "\nBefore: 0 bytes"
	move := tools.OutsideLine + other + "\nCommand: mv a " + other
	for mode, want := range map[string][4]string{
		"":        {"ask", "ask", "ask", "ask"},
		"edits":   {"ask", "ask", "ask", "ask"},
		"auto":    {"allow", "ask", "ask", "allow"},
		"trusted": {"allow", "allow", "allow", "allow"},
	} {
		m.permissionMode = mode
		got := [4]string{m.decide(tools.ReadFolderAction, look), m.decide("Edit file", change), m.decide("Run command", move), m.decide("search the web", "Search: x")}
		if got != want {
			t.Errorf("level %q: %v, want %v", mode, got, want)
		}
	}
	m.permissionMode = "auto"
	if m.decide("Edit file", "Path: a.test.js\nBefore: 0 bytes\n+// truncate the list, then rm -rf nothing") != "allow" {
		t.Error("the words inside a file stopped an edit that can be undone")
	}
	m.permissionMode = ""
	// A rule for a program speaks for the open project only.
	if err := m.addRule("run command", "mv", "allow"); err != nil {
		t.Fatal(err)
	}
	if m.decide("Run command", move) != "ask" {
		t.Error("a saved command rule reached another folder")
	}
	m.sessionRules = []approvalRule{{Tool: "read folder", Pattern: other, Action: "allow"}, {Tool: "web", Pattern: "*", Action: "allow"}}
	if m.decide(tools.ReadFolderAction, "Folder: "+filepath.Join(other, "sub")) != "allow" || m.decide(tools.ReadFolderAction, look+"-else") != "ask" {
		t.Error("a folder allowed for the session must cover what is in it and nothing beside it")
	}
	if m.decide("fetch web page", "https://a.example/x") != "allow" {
		t.Error("the web allowed for the session still asks")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	m.sessionRules = []approvalRule{{Tool: "read folder", Pattern: home, Action: "allow"}}
	if m.decide(tools.ReadFolderAction, "Folder: "+home) != "allow" || m.decide(tools.ReadFolderAction, "Folder: "+filepath.Join(home, "private")) != "ask" {
		t.Error("a yes for the home folder's own files opened everything under it")
	}
	m.sessionRules = []approvalRule{{Tool: "web", Pattern: "a.example", Action: "allow"}}
	for page, want := range map[string]string{"https://a.example/x": "allow", "https://docs.a.example": "allow", "https://nota.example": "ask", "https://b.example/?a.example": "ask"} {
		if got := m.decide("fetch web page", page); got != want {
			t.Errorf("%s: %s, want %s", page, got, want)
		}
	}
}

func TestAStoppedTurnKnowsWhatItWrote(t *testing.T) {
	m, root := workerModel(t, "")
	m.project.ApproveCommand = approveAll
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	m.agent = &agent.Agent{Tools: registry, Provider: orchestraScript(func(req provider.Request) (provider.Stream, error) {
		if calls++; calls > 1 {
			return nil, errors.New("stopped")
		}
		return (&scriptProvider{responses: [][]provider.Event{{{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: []byte(`{"path":"new.txt","content":"x"}`)}}}}}}).Stream(context.Background(), req)
	})}
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
	m.runTurn("write new.txt")()
	done := (<-m.streamQueue).(turnDoneMsg)
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err != nil || done.err == nil {
		t.Fatalf("the order was not carried out before the stop: %v, %v", err, done.err)
	}
	last := done.turn.Messages[len(done.turn.Messages)-1]
	if !last.Note || !strings.Contains(last.Content, "Files written (1): new.txt") {
		t.Fatalf("the stop left no record of the file: %+v", last)
	}
	_, id, err := m.project.RewindPreview(false)
	if err == nil {
		_, err = m.project.Rewind(false, id)
	}
	if err != nil {
		t.Fatalf("a change made in conversation cannot be undone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("undo left the file")
	}
}

func TestSavedOutputsStayOutOfTheProjectFolder(t *testing.T) {
	m, root := workerModel(t, "")
	m.project.StateDir = m.stateDir
	_ = os.RemoveAll(filepath.Join(root, ".mrcode"))
	path, err := m.spillArtifact("a long output")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".mrcode")); !os.IsNotExist(err) {
		t.Fatal("saving an output left a folder in the project")
	}
	registry, _ := agent.NewToolRegistry(m.project.Tools()...)
	args, _ := json.Marshal(map[string]string{"path": path})
	got, err := registry.Lookup("read_file").Call(context.Background(), args)
	if err != nil || !strings.Contains(got.Content, "a long output") {
		t.Fatalf("the saved output cannot be read back: %+v %v", got, err)
	}
}

func TestTheModelKnowsItsOwnProgram(t *testing.T) {
	m := testModel()
	m.permissionMode = "auto"
	about := m.aboutMrCode() + m.setNow()
	for _, want := range []string{"terminal", m.root, permissionLabel("auto"), "test-model", aboutSelf} {
		if !strings.Contains(about, want) {
			t.Errorf("missing %q", want)
		}
	}
	// The rest is in his guide, a search away.
	guide := ""
	for _, part := range guideParts() {
		guide += part.text
	}
	work, err := os.ReadFile("../../ownskills/about-mr-code/how-i-work.md")
	if err != nil {
		t.Fatal(err)
	}
	guide += strings.ToLower(string(work))
	for _, c := range slashCommands {
		if !strings.Contains(guide, "| `/"+c.Name+"` |") {
			t.Errorf("the guide lacks /%s", c.Name)
		}
	}
	for _, want := range []string{"**understand first.**", "**one locked blueprint.**", "**proof, not promises.**", "**the owner decides.**"} {
		if !strings.Contains(guide, want) {
			t.Errorf("the guide lacks %q", want)
		}
	}
}

func TestMovingBetweenProjectsAsksAndOffersTheChat(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	from, to := filepath.Join(home, "one"), filepath.Join(home, "two")
	for _, dir := range []string{from, to} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	answer, opened := false, ""
	tool := openProjectTool(home, from, func(_ context.Context, action, detail string) (bool, error) {
		if action != "Open project" || !strings.Contains(detail, to) || !strings.Contains(detail, from) {
			t.Fatalf("the card does not name both folders: %s %s", action, detail)
		}
		return answer, nil
	}, func(path string, _ bool) { opened = path })
	args, _ := json.Marshal(map[string]string{"path": to})
	if r, err := tool.Call(context.Background(), args); err != nil || !r.IsError || opened != "" || !strings.Contains(r.Content, "by its full path") {
		t.Fatalf("a no still moved the conversation: %+v %v %q", r, err, opened)
	}
	answer = true
	if r, err := tool.Call(context.Background(), args); err != nil || r.IsError || opened != to {
		t.Fatalf("a yes did not open the folder: %+v %v %q", r, err, opened)
	}

	m := testModel()
	m.root, m.stateDir = from, t.TempDir()
	m.messages = []provider.Message{{Role: "user", Content: "build it"}}
	next, cmd := m.runCommand("/project " + to)
	if cmd != nil || next.menu == nil || len(next.menu.items) != 2 {
		t.Fatal("/project between projects must ask about the chat")
	}
	useHome(t.Setenv, t.TempDir())
	next.menu.items[0].pick(next)
	dir, _ := sessionDir(to)
	data, err := os.ReadFile(filepath.Join(dir, next.openSession+".json"))
	if err != nil || !strings.Contains(string(data), "build it") || !strings.Contains(strings.ReplaceAll(string(data), `\\`, `\`), "The owner opened "+to) || !next.openWaits {
		t.Fatalf("the chat did not move with the owner's choice told: %v %s", err, data)
	}
}
