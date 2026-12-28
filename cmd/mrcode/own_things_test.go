package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// What a server says about using it reaches Main, the Coder of each new task
// and, after a summary, Main again.
func TestAServersOwnWordsReachMainAndTheCoder(t *testing.T) {
	ownSettings(t)
	server := mcp.NewServer(&mcp.Implementation{Name: "cloud"}, &mcp.ServerOptions{Instructions: "Use run_script, never the cloud command line."})
	server.AddTool(&mcp.Tool{Name: "run_script", Description: "Run a script against the cloud account", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	})
	web := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	defer web.Close()

	m, root := workerModel(t, laneBlueprint)
	putFile(t, root, "reads_it.py", "open('a.txt')\n")
	m.mcpContext, m.mcpClients = context.Background(), map[string]mcpConnection{}
	m.Update(m.mcpCommand("/mcp connect cloud " + web.URL)())
	if len(m.mcpClients["cloud"].tools) != 1 {
		t.Fatalf("not connected: %s", m.transcript)
	}
	defer m.mcpClients["cloud"].session.Close()

	const words = "never the cloud command line"
	if note := m.serversNote(false, true); !strings.Contains(note, words) {
		t.Fatalf("Main is not told:\n%s", note)
	}
	if again := m.serversNote(false, true); again != "" {
		t.Fatalf("told twice:\n%s", again)
	}
	m.Update(compactMsg{messages: m.messages})
	if note := m.serversNote(false, true); !strings.Contains(note, words) {
		t.Fatal("not told again after a summary")
	}

	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	withModel(t, m)
	m.coderModel = "coder"
	seen := ""
	main := 0
	work := agent.Agent{Model: "main", Instructions: m.aboutMrCode(), Tools: projectTools, Connected: m.connectedTools, Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
		if r.Model == "coder" {
			seen = requestText(r)
			return sayStep("NEEDS_MAIN: nothing")
		}
		if main++; main == 1 {
			return toolStep("delegate_task", `{"task_id":"1","model_id":"","instructions":"Go."}`)
		}
		return sayStep("NEEDS_OWNER: stop")
	})}
	job, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	_, lock, err := m.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	_, _ = m.runOrchestra(tools.FromConversation(context.Background(), ""), &work, nil, "Go on.", nil)
	if !strings.Contains(seen, words) {
		t.Fatalf("the Coder is not told:\n%.600s", seen)
	}
	// The Coder is told of itself, with the tools it really has, not of Main.
	_, self, _ := strings.Cut(seen, "Who you are\n")
	self, _, _ = strings.Cut(self, "\n\n")
	if !strings.Contains(self, "You are Mr. Code's Coder") || !strings.Contains(self, "read_file") || strings.Contains(self, "delegate_task") || strings.Contains(seen, "You are Main") {
		t.Fatalf("the Coder is told it is Main:\n%s", self)
	}
	if !strings.Contains(seen, "reads_it.py (by name)") {
		t.Fatal("the Coder is not told who else uses the file")
	}

	found, err := m.skillTool().Call(context.Background(), json.RawMessage(`{"search":"cloud account script"}`))
	if err != nil || !strings.Contains(found.Content, "mcp_cloud_run_script") {
		t.Fatalf("the search does not find it: %+v %v", found, err)
	}
}

// One search finds the best matches first, and reads a description written on
// the lines below its name.
func TestSearchFindsWhatFitsTheJob(t *testing.T) {
	m := testModel()
	m.root, m.stateDir, m.projectTrusted = t.TempDir(), t.TempDir(), true
	for name, text := range map[string]string{
		"aws-containers": "description: >-\n  Run containers on\n  ECS and Fargate\nlicense: x",
		"aws-billing":    "description: Read the AWS bill",
		"draws":          "description: Draws charts",
	} {
		folder := filepath.Join(m.root, ".agents", "skills", name)
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\nname: "+name+"\n"+text+"\n---\nx"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := m.skillTool().Call(context.Background(), json.RawMessage(`{"search":"aws deploy ecs containers"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Content, "aws-containers (project): Run containers on ECS and Fargate\n") && !strings.HasSuffix(got.Content, "aws-containers (project): Run containers on ECS and Fargate") {
		t.Fatalf("the skill that fits is not there with its words:\n%s", got.Content)
	}
	if strings.Contains(got.Content, "- draws") {
		t.Fatalf("part of a word counted:\n%s", got.Content)
	}
	if got, _ = m.skillTool().Call(context.Background(), json.RawMessage(`{"search":"permission level"}`)); !strings.Contains(got.Content, "/permissions") {
		t.Fatalf("his own commands are not found:\n%s", got.Content)
	}
	theirs := filepath.Join(m.root, ".claude", "skills", "kubernetes-help")
	if err := os.MkdirAll(theirs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(theirs, "SKILL.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	otherSkillsKept.at = time.Time{}
	for _, trusted := range []bool{true, false} {
		m.projectTrusted = trusted
		got, _ = m.skillTool().Call(context.Background(), json.RawMessage(`{"search":"kubernetes"}`))
		if strings.Contains(got.Content, "- kubernetes-help (project Claude Code)") != trusted {
			t.Fatalf("trusted %t, another agent's skill:\n%s", trusted, got.Content)
		}
	}
}

// A skill kept by another agent's plugin is loaded where it is: its folder is
// real, the file it names opens, its script runs in the sandbox by the path
// given, and the names it uses are said in Mr. Code's own.
func TestAnotherAgentsSkillWorks(t *testing.T) {
	ownSettings(t)
	home := os.Getenv("HOME")
	m, _ := workerModel(t, "")
	m.project.ApproveCommand = approveAll
	for _, version := range []string{"1.0", "2.0"} {
		dir := filepath.Join(home, ".claude", "plugins", "cache", "shop", "maker", version, "skills", "count-rows")
		putFile(t, dir, "SKILL.md", "---\ndescription: Count rows "+version+"\n---\nUse the Bash tool: `sh ${CLAUDE_SKILL_DIR}/scripts/count.sh`. See ${CLAUDE_PLUGIN_ROOT:-.}/shared.md and references/how.md. Ask with AskUserQuestion about $ARGUMENTS.\n")
		putFile(t, dir, "scripts/count.sh", "echo COUNTED "+version+"\n")
		putFile(t, dir, "references/how.md", "slowly")
		at, _ := time.Parse("2006", "200"+version[:1])
		if err := os.Chtimes(filepath.Join(dir, "SKILL.md"), at, at); err != nil {
			t.Fatal(err)
		}
	}
	call := func(args string) string {
		got, err := m.skillTool().Call(context.Background(), json.RawMessage(args))
		if err != nil || got.IsError {
			t.Fatalf("%s: %v %s", args, err, got.Content)
		}
		return got.Content
	}
	text := call(`{"name":"count-rows"}`)
	for _, want := range []string{"Bash is run_command", "AskUserQuestion is ask_owner", "$ARGUMENTS is what the owner asked", filepath.Join("maker", "2.0", "shared.md")} {
		if !strings.Contains(filepath.ToSlash(text), filepath.ToSlash(want)) {
			t.Fatalf("does not say %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "CLAUDE_") {
		t.Fatalf("a name only the other agent knows is left:\n%s", text)
	}
	if said, err := m.skills([]string{"/skills", "use", "count-rows"}); err != nil || len(m.activeSkills) != 1 || !strings.Contains(m.activeSkills[0], "Bash is run_command") || !strings.Contains(m.activeSkills[0], "Its folder") {
		t.Fatalf("turned on by the owner it is not in his words: %s %v %v", said, err, m.activeSkills)
	}
	if got := call(`{"name":"count-rows","file":"references/how.md"}`); !strings.Contains(got, "slowly") {
		t.Fatal(got)
	}
	if runtime.GOOS == "windows" {
		t.Skip("its script is a shell script")
	}
	command := regexp.MustCompile("`(sh [^`]+)`").FindStringSubmatch(text)
	if command == nil {
		t.Fatalf("no command to run:\n%s", text)
	}
	args, _ := json.Marshal(map[string]any{"command": command[1], "timeout_seconds": 20})
	ran := false
	for _, tool := range m.project.Tools() {
		if tool.Spec().Name == "run_command" {
			ran = true
			if got, err := tool.Call(t.Context(), args); err != nil || !strings.Contains(got.Content, "COUNTED 2.0") {
				t.Fatalf("its script does not run: %v\n%s", err, got.Content)
			}
		}
	}
	if !ran {
		t.Fatal("there is no run_command to run it with")
	}
}

// Every name a skill's words are turned into is a tool Mr. Code really has.
func TestTheNamesInASkillAreRealTools(t *testing.T) {
	source := ""
	for _, pattern := range []string{"*.go", "../../internal/*/*.go"} {
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			if !strings.HasSuffix(f, "_test.go") {
				data, _ := os.ReadFile(f)
				source += string(data)
			}
		}
	}
	if len(otherNames) == 0 {
		t.Fatal("no names to turn")
	}
	for _, n := range otherNames {
		for _, name := range regexp.MustCompile(`\b[a-z]+_[a-z_]+\b`).FindAllString(n.mine, -1) {
			if name == "mcp__server__tool" || name == "mcp_server_tool" {
				continue
			}
			if !regexp.MustCompile(`(Name: *|orchestraTool\(|toolSpec\(|tool\(|ToolSpec\{)"` + name + `"`).MatchString(source) {
				t.Errorf("no tool is named %s", name)
			}
		}
	}
}
