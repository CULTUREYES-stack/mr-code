package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

func writeFiles(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(root, name)
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(path, 0700); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// Every project family shows its facts with their files; nothing is a label.
func TestProjectFactsCoverEveryFamily(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  string
	}{
		{"iPhone app", []string{"MyApp.xcodeproj/project.pbxproj", "AppDelegate.swift", "Info.plist"}, "iOS project (Xcode)"},
		{"website", []string{"index.html", "styles.css"}, "Website"},
		{"C++", []string{"main.cpp", "CMakeLists.txt"}, "C++ source"},
		{"C#", []string{"Program.cs", "App.csproj"}, "C# project"},
		{"PHP", []string{"index.php", "composer.json"}, "PHP project"},
		{"Ruby", []string{"app.rb", "Gemfile"}, "Ruby project"},
		{"Java", []string{"Main.java"}, "Java source"},
		{"Go", []string{"go.mod", "main.go", "main_test.go", "data/rows.csv"}, "Go module"},
	}
	for _, tc := range cases {
		root := t.TempDir()
		writeFiles(t, root, tc.files...)
		line := factsLine(readProjectFacts(root))
		if !strings.Contains(line, tc.want) {
			t.Fatalf("%s: facts lack %q: %s", tc.name, tc.want, line)
		}
		if strings.Contains(strings.ToLower(line), "kind") {
			t.Fatalf("%s: facts carry a label: %s", tc.name, line)
		}
	}
	if got := factsLine(readProjectFacts(t.TempDir())); got != "" {
		t.Fatalf("an empty folder should have no facts: %q", got)
	}
}

// Types not in any list, and files deep in a tree, still make a folder non-empty.
func TestUnlistedAndDeepFilesAreNeverEmpty(t *testing.T) {
	cases := [][]string{
		{"lib/main.dart", "pubspec.yaml"},
		{"src/App.vue", "vite.config.ts"},
		{"mix.exs", "lib/x.ex"},
		{"analysis.R"},
		{"run.m"},
		{"schema.sql"},
		{"deploy.sh"},
		{"main.tf"},
		{"src/main/java/com/x/y/App.java"},
	}
	for _, files := range cases {
		root := t.TempDir()
		writeFiles(t, root, files...)
		line := factsLine(readProjectFacts(root))
		if line == "" {
			t.Fatalf("%v was reported as empty", files)
		}
	}
	deep := t.TempDir()
	writeFiles(t, deep, "src/main/java/com/x/y/App.java")
	if line := factsLine(readProjectFacts(deep)); !strings.Contains(line, "App.java") {
		t.Fatalf("a file six folders down was missed: %s", line)
	}
}

// Files only in skipped places or deeper than the scan still make the folder
// non-empty, and the facts say what was not read.
func TestUnreadPlacesAreSaid(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, "node_modules/pkg/index.js", ".git/config")
	line := factsLine(readProjectFacts(root))
	if line == "" || !strings.Contains(line, "Not read") || !strings.Contains(line, "node_modules") {
		t.Fatalf("a folder with files only in skipped places was not told: %q", line)
	}
	deep := t.TempDir()
	path := ""
	for i := 0; i < 14; i++ {
		path += fmt.Sprintf("d%d/", i)
	}
	writeFiles(t, deep, path+"file.dat")
	line = factsLine(readProjectFacts(deep))
	if line == "" || !strings.Contains(line, "Not read") || !strings.Contains(line, "deeper than 12 folders") {
		t.Fatalf("a folder with files only too deep was not told: %q", line)
	}
}

// When only part of a big folder was read, the facts say so.
func TestPartialReadIsSaid(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, "go.mod")
	many := filepath.Join(root, "src")
	os.MkdirAll(many, 0700)
	for i := 0; i < 4200; i++ {
		os.WriteFile(filepath.Join(many, fmt.Sprintf("f%05d.xyz", i)), nil, 0600)
	}
	line := factsLine(readProjectFacts(root))
	if !strings.Contains(line, "Read partially") || !strings.Contains(line, "Other files") {
		t.Fatalf("a partial read was not said: %s", line)
	}
}

// A marker in the top folder is found even when thousands of files lie below.
func TestProjectFactsFindRootMarkerAmongManyFiles(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, "go.mod", "main.go")
	many := filepath.Join(root, "aaa")
	if err := os.MkdirAll(many, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30000; i++ {
		if err := os.WriteFile(filepath.Join(many, fmt.Sprintf("f%05d.txt", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	line := factsLine(readProjectFacts(root))
	if !strings.Contains(line, "Go module: go.mod") || !strings.Contains(line, "Entry point: main.go") {
		t.Fatalf("go.mod in the top folder was not found among 30,000 files: %s", line)
	}
}

// Main records the kind and why; the owner sees it in terminal and phone and
// can correct it there; after the owner corrects it, Main cannot overwrite it.
func TestMainRecordsKindAndOwnerCorrectsItOnTheCard(t *testing.T) {
	m, root := workerModel(t, "")
	writeFiles(t, root, "go.mod", "main.go", "Dockerfile")
	if m.projectKind() != "" {
		t.Fatalf("a kind existed before Main chose one: %q", m.projectKind())
	}
	tools := m.proposeBeginTools(nil, func(string) {})
	var set agent.Tool
	for _, tool := range tools {
		if tool.Spec().Name == "set_project_kind" {
			set = tool
		}
	}
	if set == nil {
		t.Fatal("no set_project_kind tool")
	}
	for _, tool := range tools {
		if tool.Spec().Name == "propose_study" {
			if got := callTool(t, tool, map[string]string{"text": sampleStudy}); !got.IsError || !strings.Contains(got.Content, "no project kind") {
				t.Fatalf("a study went out without a kind: %+v", got)
			}
		}
	}
	if got := callTool(t, set, map[string]string{"kind": "service", "why": "go.mod and a Dockerfile, no screens"}); got.IsError {
		t.Fatalf("set_project_kind: %s", got.Content)
	}
	if got := callTool(t, set, map[string]string{"kind": "banana"}); !got.IsError {
		t.Fatal("an unknown kind was accepted")
	}
	for _, tool := range tools {
		if tool.Spec().Name == "propose_study" {
			if got := callTool(t, tool, map[string]string{"text": sampleStudy}); !got.IsError || !strings.Contains(got.Content, "judge_change") {
				t.Fatalf("a study went out before the change was judged: %+v", got)
			}
		}
	}
	judged(t, m)
	if rule := m.beginRule(); !strings.Contains(rule, "go.mod") || !strings.Contains(rule, "Kind: service") {
		t.Fatalf("the model does not get the facts and the kind:\n%s", rule)
	}
	for _, tool := range tools {
		if tool.Spec().Name == "propose_study" {
			if got := callTool(t, tool, map[string]string{"text": sampleStudy}); got.IsError {
				t.Fatalf("study: %s", got.Content)
			}
		}
	}
	card, waiting := m.waitingDraft()
	if !waiting || card.Kind != "study" {
		t.Fatalf("no study card: %+v", card)
	}
	m.specCard, m.draftReady, m.width, m.height = &card, true, 120, 60
	view := strings.Join(m.specCardView(card, 120), "\n")
	for _, want := range []string{"Project kind: service (chosen by Mr. Code: go.mod and a Dockerfile, no screens)", "go.mod", "Dockerfile", "This change is new", "pages/days.html"} {
		if !strings.Contains(view, want) {
			t.Fatalf("terminal card lacks %q:\n%s", want, view)
		}
	}
	_, ask := m.remoteScreen()
	if ask == nil || !strings.Contains(ask.Text, "Project kind: service") || !strings.Contains(ask.Text, "go.mod") || !strings.Contains(ask.Text, "This change is new") {
		t.Fatalf("phone card lacks the kind and its files: %+v", ask)
	}
	choice := -1
	for i, c := range m.planChoices() {
		if c == "kind" {
			choice = i
		}
	}
	if choice < 0 {
		t.Fatalf("the card offers no correction: %v", m.planChoices())
	}
	m.specChoice = choice
	m.choosePlan()
	if m.projectKind() != "data" || strings.TrimSpace(m.beginText("kind.by")) != "owner" {
		t.Fatalf("correction did not stick: %q %q", m.projectKind(), m.beginText("kind.by"))
	}
	was := m.specCard
	m.specCard = &specCard{Straight: "a small change", KindLine: m.kindLine()}
	if !slices.Contains(m.planChoices(), "kind") {
		t.Fatalf("a plan with no study before it offers no correction: %v", m.planChoices())
	}
	m.specCard = was
	if again := strings.Join(m.specCardView(card, 120), "\n"); !strings.Contains(again, "Project kind: data (set by you)") {
		t.Fatalf("corrected kind not on the card:\n%s", again)
	}
	if got := callTool(t, set, map[string]string{"kind": "service", "why": "changed my mind"}); !got.IsError || !strings.Contains(got.Content, "owner set the project kind") {
		t.Fatalf("Main overwrote the owner's kind: %+v", got)
	}
	if m.projectKind() != "data" {
		t.Fatalf("owner's kind changed: %q", m.projectKind())
	}
}

// A design never goes out without a kind, whatever path led to it.
func TestDesignNeedsAKindOnEveryWayIn(t *testing.T) {
	m, _ := workerModel(t, "")
	tools := m.proposeBeginTools(nil, func(string) {})
	var design agent.Tool
	for _, tool := range tools {
		if tool.Spec().Name == "propose_design" {
			design = tool
		}
	}
	if design == nil {
		t.Fatal("no propose_design")
	}
	for _, way := range []string{"study approved", "study skipped"} {
		os.RemoveAll(filepath.Join(m.stateDir, "start"))
		if way == "study approved" {
			writeState(m.beginPath("study.md"), []byte(sampleStudy), false)
		} else {
			writeState(m.beginPath("skipped"), []byte("fix"), false)
		}
		if got := callTool(t, design, map[string]string{"text": sampleDesign}); !got.IsError || !strings.Contains(got.Content, "no project kind") {
			t.Fatalf("%s: a design went out without a kind: %+v", way, got)
		}
	}
	// A design card waiting when the kind is gone cannot be approved either.
	m.setProjectKind("service", "main", "")
	writeState(m.beginPath("design.draft.md"), []byte(sampleDesign), false)
	card, waiting := m.waitingDraft()
	if !waiting || card.Kind != "design" {
		t.Fatalf("no design card: %+v", card)
	}
	m.specCard, m.draftReady = &card, true
	os.Remove(m.beginPath("kind"))
	m.approveBegin(false)
	if m.beginText("design.md") != "" {
		t.Fatalf("a design was approved without a kind")
	}
	refused := false
	for _, b := range m.blocks {
		if strings.Contains(b.body, "no project kind") {
			refused = true
		}
	}
	if !refused {
		t.Fatalf("no refusal shown: %+v", m.blocks)
	}
}

// A design is not required to have screens unless the kind has them; changing
// the kind on the card to a visual one stops approval until screens are there.
func TestDesignScreensFollowTheKindAtProposalAndAtApproval(t *testing.T) {
	design := beginParts["design"]
	noScreens := sampleDesign
	at := strings.Index(noScreens, "## Screens")
	end := strings.Index(noScreens, "## Languages")
	noScreens = noScreens[:at] + noScreens[end:]
	for _, kind := range []string{"service", "data", "calculation", "ML", "library", ""} {
		if err := design.complete(noScreens, kind); err != nil {
			t.Fatalf("kind %q should not need Screens: %v", kind, err)
		}
	}
	for _, kind := range []string{"app", "mixed"} {
		if err := design.complete(noScreens, kind); err == nil || !strings.Contains(err.Error(), "Screens") {
			t.Fatalf("kind %q should need Screens: %v", kind, err)
		}
	}
	liveGone := strings.Replace(noScreens, "## Live test as a user", "## Something else", 1)
	if err := design.complete(liveGone, "service"); err == nil || !strings.Contains(err.Error(), "Live test as a user") {
		t.Fatalf("the live test as a user must stay for every project: %v", err)
	}

	// Design drafted for a non-visual kind, then the owner corrects to app.
	m, _ := workerModel(t, "")
	m.setProjectKind("service", "main", "")
	if err := writeState(m.beginPath("study.md"), []byte(sampleStudy), false); err != nil {
		t.Fatal(err)
	}
	if err := writeState(m.beginPath("design.draft.md"), []byte(noScreens), false); err != nil {
		t.Fatal(err)
	}
	card, waiting := m.waitingDraft()
	if !waiting || card.Kind != "design" {
		t.Fatalf("no design card: %+v", card)
	}
	m.specCard, m.draftReady = &card, true
	if err := m.setProjectKind("app", "owner", ""); err != nil {
		t.Fatal(err)
	}
	m.width, m.height = 120, 60
	m.approveBegin(false)
	if m.beginText("design.md") != "" || m.beginText("design.draft.md") == "" {
		t.Fatalf("a design without screens was approved under app (or the draft was lost)")
	}
	found := false
	for _, b := range m.blocks {
		if strings.Contains(b.body, "is not approved because") && strings.Contains(b.body, "Mr. Code will fix it") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the refusal was not a plain sentence asking Main to fix it: %+v", m.blocks)
	}
}

// What the project is made of reaches the talk, the work, the Coder and a run
// without a screen, not only the study.
func TestEveryTurnKnowsTheProject(t *testing.T) {
	has := func(sent []provider.Request, want string) bool {
		for _, request := range sent {
			for _, message := range request.Messages {
				if strings.Contains(message.Content, want) {
					return true
				}
			}
		}
		return false
	}
	for _, act := range []string{"", "work"} {
		m, root := workerModel(t, workerBlueprint)
		m.streamQueue, m.coderModel, m.modelCatalog = make(chan tea.Msg, 1024), "coder", []openai.Model{{ID: "coder"}}
		if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		line := m.projectLine()
		if line == "" || strings.Contains(line, ".git") {
			t.Fatalf("a project with go.mod: %q", line)
		}
		var replies []provider.Event
		if act == "work" {
			replies = []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "d", Name: "delegate_task", Arguments: []byte(`{"task_id":"1","model_id":"","instructions":"Look first."}`)}}}}
		}
		sent := roleRequests(t, m, act, replies...)
		if !has(sent[m.modelName], line) {
			t.Fatalf("%q: Main is not told %q", act, line)
		}
		if act == "work" && !has(sent["coder"], strings.TrimPrefix(line, "\n- ")) {
			t.Fatalf("the Coder is not told %q", line)
		}
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	told := false
	url := localModel(t, func(_ int, body string) []frame {
		told = told || strings.Contains(body, "Go module")
		return saysText("The answer.")
	})
	if out := runProgram(t, root, url, nil, "run", "a question"); out.code != 0 || !told {
		t.Fatalf("a run without a screen is not told what the project is: %+v", out)
	}
}
