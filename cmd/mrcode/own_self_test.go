package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/docs"
	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

func ownHome(t *testing.T) (*model, string) {
	t.Helper()
	ownSettings(t)
	if err := putOwnSkills(); err != nil {
		t.Fatal(err)
	}
	m := testModel()
	m.root, m.stateDir, m.projectTrusted = t.TempDir(), t.TempDir(), true
	return &m, filepath.Join(mrcodeHome(), "skills")
}

func putSkill(t *testing.T, dir, name, about string) {
	t.Helper()
	putFile(t, filepath.Join(dir, name), "SKILL.md", "---\nname: "+name+"\ndescription: "+about+"\n---\nBODY OF "+name)
}

func useSkill(t *testing.T, m *model, args string) string {
	t.Helper()
	got, err := m.skillTool().Call(context.Background(), json.RawMessage(args))
	if err != nil || got.IsError {
		t.Fatalf("%s: %v %s", args, err, got.Content)
	}
	return got.Content
}

// His own skills come with him, the owner's of the same name wins, and what
// the owner changed is never lost to a new version.
func TestHisOwnSkillsComeWithHim(t *testing.T) {
	m, skills := ownHome(t)
	list := m.skillCatalog()
	if !strings.Contains(list, "- about-mr-code: ") || !strings.Contains(list, "- app-design: ") {
		t.Fatalf("not in the list:\n%s", list)
	}
	useSkill(t, m, `{"name":"app-design","file":"arabic.md"}`)

	own := filepath.Join(skills, ownFolder)
	putFile(t, own, "app-design/SKILL.md", "MY WORDS")
	if err := putOwnSkills(); err != nil {
		t.Fatal(err)
	}
	if got := useSkill(t, m, `{"name":"app-design"}`); !strings.Contains(got, "MY WORDS") {
		t.Fatal("the owner's change was undone at the next start")
	}
	putFile(t, own, ownMark, "an older version")
	if err := putOwnSkills(); err != nil {
		t.Fatal(err)
	}
	aside, _ := filepath.Glob(own + ".changed-*/app-design/SKILL.md")
	if len(aside) != 1 {
		t.Fatalf("the owner's words were not kept: %v", aside)
	}
	if got := useSkill(t, m, `{"name":"app-design"}`); strings.Contains(got, "MY WORDS") {
		t.Fatal("the new version did not arrive")
	}
	// Opening the folder in the Finder is not a change.
	putFile(t, own, ".DS_Store", "x")
	putFile(t, own, ownMark, filesSum(filesUnder(own)))
	if err := putOwnSkills(); err != nil {
		t.Fatal(err)
	}
	if mark, _ := os.ReadFile(filepath.Join(own, ownMark)); string(mark) != filesSum(ownSkillFiles()) {
		t.Fatal("not brought up to date")
	}
	if aside, _ = filepath.Glob(own + ".changed-*"); len(aside) != 1 {
		t.Fatalf("a hidden file counted as the owner's change: %v", aside)
	}
	// Two windows starting at once leave one whole set.
	if err := os.RemoveAll(own); err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	for range 4 {
		go func() { done <- putOwnSkills() }()
	}
	for range 4 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if whole := filesSum(filesUnder(own)); whole != filesSum(ownSkillFiles()) {
		t.Fatal("two windows left half a set")
	}
	if aside, _ = filepath.Glob(own + ".changed-*"); len(aside) != 1 {
		t.Fatalf("set aside for nothing: %v", aside)
	}
	putSkill(t, skills, "app-design", "The owner's own way")
	if got := useSkill(t, m, `{"name":"app-design"}`); !strings.Contains(got, "BODY OF app-design") {
		t.Fatalf("the owner's skill does not win:\n%s", got)
	}
	left, _ := filepath.Glob(filepath.Join(skills, ".mr-code-*"))
	if len(left) > 0 {
		t.Fatalf("left behind: %v", left)
	}
}

// Every line of the guide is in one of its parts, and every part opens.
func TestTheWholeGuideIsInHim(t *testing.T) {
	// The plan of your own that the guide shows is one he can read.
	usage := strings.ReplaceAll(docs.Usage, "\r\n", "\n")
	_, example, _ := strings.Cut(usage, "in a file of your own")
	_, example, _ = strings.Cut(example, "```markdown\n")
	example, _, _ = strings.Cut(example, "```")
	if tasks := spec.Parse(example).Tasks; len(tasks) != 1 || tasks[0].Check != "npm run test:e2e" || len(tasks[0].Touches) != 1 {
		t.Errorf("the guide's example plan is read as %+v", tasks)
	}
	m, _ := ownHome(t)
	index, all := useSkill(t, m, `{"name":"about-mr-code"}`), ""
	for _, part := range guideParts() {
		all += part.text
		if !strings.Contains(index, "- "+part.file+": ") {
			t.Errorf("%s is not named", part.file)
		}
		if got := useSkill(t, m, `{"name":"about-mr-code","file":"`+part.file+`"}`); !strings.Contains(got, part.title) {
			t.Errorf("%s does not open", part.file)
		}
	}
	if strings.Contains(all, "](#") {
		t.Error("a part holds a link that leads nowhere in it")
	}
	for _, line := range strings.Split(usage, "\n") {
		if line = inPageLink.ReplaceAllString(strings.TrimSpace(line), `"$1"`); line != "" && !strings.HasPrefix(line, "#") && !strings.Contains(all, line) {
			t.Errorf("lost: %.80s", line)
		}
	}
}

// Plain words find the right skill first, and the right command or part of the
// guide; common words do not bury it.
func TestPlainWordsFindTheRightThing(t *testing.T) {
	m, skills := ownHome(t)
	for name, about := range map[string]string{
		"aws-app-monetization": "Sets up pricing and billing for the app and makes the plans",
		"build-mcp-app":        "Use when the user asks to make the app or build the app",
		"convert-web-app":      "Make the web app the MCP app",
		"neon-postgres":        "Postgres migrations and branches",
	} {
		putSkill(t, skills, name, about)
	}
	for words, want := range map[string]string{
		"make the app beautiful":         "- app-design (",
		"arabic right to left":           "- app-design (",
		"postgres migration":             "- neon-postgres (",
		"connect my phone to Mr. Code":   "- phone-remote-nod.md: ",
		"how much money may he spend":    "- spending.md: ",
		"undo the last change to a file": "- /undo: ",
	} {
		got := useSkill(t, m, `{"search":"`+words+`"}`)
		lines := strings.Split(got, "\n")
		skill := strings.HasSuffix(want, " (")
		if skill && !strings.HasPrefix(lines[1], want) || !strings.Contains(got, "\n"+want) {
			t.Errorf("%q gives\n%s", words, got)
		}
	}
}

// The list follows what the project is made of, never the alphabet.
func TestTheListFollowsTheProject(t *testing.T) {
	m, _ := ownHome(t)
	shared := filepath.Join(os.Getenv("HOME"), ".agents", "skills")
	for _, name := range []string{"aaa-gpu", "stripe-payments", "react-expert", "aws-sdk-usage", "text-to-speech"} {
		putSkill(t, shared, name, strings.Repeat(name+" does this. ", 12))
	}
	putFile(t, m.root, "package.json", `{"dependencies":{"react":"19","@aws-sdk/client-s3":"3"},"devDependencies":{"stripe":"1"}}`)
	saved := skillsKB
	t.Cleanup(func() { skillsKB = saved })
	skillsKB = 1
	list := m.skillCatalog()
	if strings.Contains(list, "- aaa-gpu") || strings.Contains(list, "- text-to-speech") || !strings.Contains(list, "- react-expert: ") {
		t.Fatalf("the wrong ones are listed:\n%s", list)
	}
	if again := m.skillCatalog(); again != list {
		t.Fatal("the list moves from turn to turn")
	}
	names := []string{"aaa-gpu", "stripe-payments", "react-expert", "aws-sdk-usage", "text-to-speech"}
	if got := fitting(names, m.madeOf(), 8); !slices.Equal(got, []string{"react-expert", "aws-sdk-usage", "stripe-payments"}) {
		t.Fatalf("fits: %v", got)
	}
	for file, text := range map[string]string{
		"go.mod":           "module x\n\ngo 1.25\n\nrequire (\n\tgithub.com/stripe/stripe-go/v81 v81.0.0\n\tgolang.org/x/text v0.3.0\n\tgithub.com/a/text v0.3.0 // indirect\n)\n",
		"requirements.txt": "stripe-go==1.0\n# text\nnumpy>=2\n",
		"Gemfile":          "source 'https://rubygems.org'\ngem 'stripe-go', '~> 1'\n",
	} {
		if got := packageNames(file, []byte(text)); !slices.Contains(got, "stripe-go") || slices.Contains(got, "text") {
			t.Errorf("%s: %v", file, got)
		}
	}
}

// The study and the design lead to what he has for them.
func TestTheWorkLeadsToWhatHeHas(t *testing.T) {
	m, _ := ownHome(t)
	m.messages = []provider.Message{{Role: "user", Content: "make it beautiful"}}
	got, err := m.judgeChangeTool().Call(context.Background(), json.RawMessage(`{"files":["index.html"],"know_how":"visual design of an app","unknown":[],"can_undo":true,"undo":"git"}`))
	if err != nil || got.IsError || !strings.Contains(got.Content, "- app-design (") || strings.Contains(got.Content, kindCommands) {
		t.Fatalf("judging the change does not name it: %v\n%s", err, got.Content)
	}
	if err := os.MkdirAll(filepath.Join(m.stateDir, "start"), 0o700); err != nil {
		t.Fatal(err)
	}
	putFile(t, m.stateDir, "start/study.md", sampleStudy)
	chose(t, m, fullPlanKind)
	for kind, want := range map[string]bool{"app": true, "service": false} {
		if err := m.setProjectKind(kind, "main", "x"); err != nil {
			t.Fatal(err)
		}
		if rule := m.beginRule(); strings.Contains(rule, "the skill app-design") != want {
			t.Errorf("%s: %s", kind, rule)
		}
	}
}

// An advisor is told of the tools it has, not of Main's.
func TestAnAdvisorKnowsItsLimits(t *testing.T) {
	m, _ := workerModel(t, "")
	registry, err := agent.NewToolRegistry(append(m.project.Tools(), m.skillTool())...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"), registry.Lookup("search_files"), registry.Lookup("use_skill"))
	seen := ""
	main := &agent.Agent{Model: "main", Instructions: "RULES" + m.aboutMrCode() + "\n\nBLUEPRINT", Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
		seen = requestText(r)
		return sayStep("Fine.")
	})}
	m.consult(context.Background(), main, "advisor", []string{"judge"}, "Is it right?", "x", false, nil, func(string, string, string, string) {})
	if !strings.Contains(seen, "Your tools: read_file, search_files, use_skill.") || !strings.Contains(seen, "change nothing") {
		t.Fatalf("not told its limits:\n%.900s", seen)
	}
	if !strings.Contains(seen, "use_skill search finds") || !strings.Contains(seen, "You write no file and run no command") {
		t.Fatalf("not told how it finds a skill, or that it only answers:\n%.900s", seen)
	}
	if strings.Contains(seen, aboutSelf) || strings.Contains(seen, "Your guide") || strings.Contains(seen, "page of your guide") {
		t.Fatal("handed Mr. Code's own guide")
	}
	if list := "- " + aboutSelf + ": how he works\n- other: more"; withoutGuide(list) != "- other: more" {
		t.Fatalf("the skills list still names the guide: %q", withoutGuide(list))
	}
	home, _ := ownHome(t)
	for guide, want := range map[bool]bool{true: false, false: true} {
		got, err := home.skillsFor(guide).Call(context.Background(), json.RawMessage(`{"name":"`+aboutSelf+`"}`))
		if err != nil || got.IsError != want {
			t.Fatalf("guide %t: %+v %v", guide, got, err)
		}
	}
	if got := m.asRole("OTHER WORDS", "- You are x.", m.reviewTools); !strings.Contains(got, "OTHER WORDS") || !strings.Contains(got, "You are x.") {
		t.Fatalf("the card is lost: %s", got)
	}
	if strings.Contains(seen, "You do it with your tools") || strings.Contains(seen, "You read and change files") || !strings.Contains(seen, "BLUEPRINT") {
		t.Fatalf("told it is Main, or lost the plan:\n%.900s", seen)
	}
}

// /skills opens with his own and the owner's, then by subject, on the phone too.
func TestSkillsAreShownBySubject(t *testing.T) {
	m, skills := ownHome(t)
	putSkill(t, skills, "my-way", "What I like")
	shared := filepath.Join(os.Getenv("HOME"), ".agents", "skills")
	putSkill(t, shared, "nice-screens", "Figma to UI design")
	putSkill(t, shared, "api-designer", "Design an API")
	putSkill(t, shared, "pg-help", "Tune a Postgres database")
	putSkill(t, shared, "zzz", "Nothing known")
	m.skillsMenu()
	_, ask := m.remoteScreen()
	var heads []string
	for _, row := range ask.Rows {
		heads = append(heads, row.Label)
	}
	want := []string{ownSource, addedByOwner, "Database", "Design", "Development", otherGroup}
	at := slices.Index(heads, ownSource)
	if at < 0 || len(heads) < at+len(want) || !slices.Equal(heads[at:at+len(want)], want) {
		t.Fatalf("shown: %v", heads)
	}
}

// The Coder and the advisors hear who leads them, in one account of
// themselves, and get no duty or verdict that is Main's.
func TestTheTeamHearsItsOwnWords(t *testing.T) {
	said := forTheTeam.Replace("rules" + ownerOrders + sayFirst + "\n- " + toOwner + rulesInPlan)
	for _, not := range []string{"Only the owner gives orders", "Before a group", "goes to the owner", "With each plan"} {
		if strings.Contains(said, not) {
			t.Errorf("%q reached the team: %s", not, said)
		}
	}
	m := testModel()
	once := m.asRole("start"+m.aboutMrCode()+"\n\nRules\n- one", "- You talk.", nil)
	twice := m.asRole(once, "- You advise.", nil)
	if strings.Count(twice, "Who you are") != 1 || strings.Contains(twice, "You talk") || !strings.Contains(twice, "Rules\n- one") {
		t.Errorf("one account of itself: %s", twice)
	}
	for _, verdict := range []string{checkCannotTell, checkTooWeak, askFirst, onlyOwnerSettles} {
		if got := forTheCoder.Replace("x" + verdict); strings.Contains(got, "NEEDS_OWNER") || strings.Contains(got, "propose_plan") || strings.Contains(got, "Ask the owner") {
			t.Errorf("Main's verdict reached the Coder: %s", got)
		}
	}
}

// Each advisor of the finished work gets its own early points and no other's,
// and one that answers alone has no earlier design or plan in front of it.
func TestAnAdvisorSeesNoOtherAdvisorsWords(t *testing.T) {
	m, _ := workerModel(t, oneNote)
	m.judgeModels = []string{"first", "second"}
	putFile(t, m.stateDir, "start/views.md", "first: mine\nOPEN: Early point one.\nTEST: a\nsecond: other\nOPEN: Early point two.\nTEST: b\n")
	putFile(t, m.stateDir, "start/design.md", "THE OLD DESIGN")
	registry, _ := agent.NewToolRegistry(m.project.Tools()...)
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
	plan, _, _, open := m.openPlan()
	if !open {
		t.Fatal("no plan is open")
	}
	seen := map[string]string{}
	var mu sync.Mutex
	main := &agent.Agent{Model: "main", Instructions: "RULES" + m.aboutMrCode() + lockedNote(plan) + m.beginNote(), Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
		mu.Lock()
		seen[r.Model] = requestText(r)
		mu.Unlock()
		return sayStep("Fine.")
	})}
	ask := func(what string) {
		m.consult(context.Background(), main, "Advisor", m.judgeModels, wholeReview(what, "BODY", "- words"), "x", false, nil, func(string, string, string, string) {})
	}
	ask(finishedWork)
	if !strings.Contains(seen["first"], "Early point one") || strings.Contains(seen["first"], "Early point two") || !strings.Contains(seen["second"], "Early point two") || strings.Contains(seen["second"], "Early point one") {
		t.Fatalf("an advisor lacks its own early point or has the other's:\n%s", seen["first"])
	}
	if !strings.Contains(seen["first"], "Locked blueprint") || !strings.Contains(seen["first"], "THE OLD DESIGN") {
		t.Fatal("the finished work is read without its plan and design")
	}
	ask(ownView)
	if strings.Contains(seen["first"], "Locked blueprint") || strings.Contains(seen["first"], "THE OLD DESIGN") || strings.Contains(seen["first"], "Early point") {
		t.Fatalf("asked for its own answer with an earlier one in front of it:\n%s", seen["first"])
	}
	if strings.Contains(seen["first"], "You are Mr. Code") {
		t.Fatal("told it is Mr. Code and his advisor at once")
	}
}
