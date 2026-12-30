package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

const fakeKey = "sk_live_FaKe0FaKe1FaKe2FaKe3"

func use(t *testing.T, p *Project, tool string, args map[string]any) string {
	t.Helper()
	for _, candidate := range p.Tools() {
		if candidate.Spec().Name == tool {
			raw, _ := json.Marshal(args)
			result, err := candidate.Call(context.Background(), raw)
			if err != nil {
				return result.Content + err.Error()
			}
			return result.Content
		}
	}
	t.Fatalf("no tool %s", tool)
	return ""
}

func TestKeysAreKnownByShapeAndBySetting(t *testing.T) {
	for text, key := range map[string]string{
		"x SG.FaKe0FaKe0FaKe0FaKe0.FaKe0FaKe0FaKe0FaKe0FaKe0 y":            "SG.FaKe0FaKe0FaKe0FaKe0.FaKe0FaKe0FaKe0FaKe0FaKe0",
		"TELEGRAM_BOT_TOKEN=123456789:FaKe0FaKe0FaKe0FaKe0FaKe0FaKe0FaKe0": "123456789:FaKe0FaKe0FaKe0FaKe0FaKe0FaKe0FaKe0",
		"Authorization: Bearer FaKe0FaKe0FaKe0FaKe0FaKe0":                  "FaKe0FaKe0FaKe0FaKe0FaKe0",
		"DATABASE_URL=postgres://admin:Fake1234word@db.test/x":             "Fake1234word",
		"DB_PASSWORD=correcthorsebattery":                                  "correcthorsebattery",
		"DB_PASSWORD=Xy7!kq#99zz$":                                         "Xy7!kq#99zz$",
		"export STRIPE_KEY=fakefake0fakefake1":                             "fakefake0fakefake1",
	} {
		if got := MaskKeys(text); strings.Contains(got, key) {
			t.Errorf("not hidden: %s", got)
		}
	}
	for _, text := range []string{
		"const key = process.env.API_KEY", "PASSWORD=$(cat x)", "API_KEY=your_key_here_1", "DB_PASSWORD=changeme123", "SORT_KEY=created_at",
		"password: string", "https://user:password@example.test/", "PRIMARY_KEY=customers.id", "a tokenizer of 32000 tokens", "MAX_TOKENS=4096", "commit 9b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c",
	} {
		if got := MaskKeys(text); got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
}

// A key the owner gave, or one kept in .env, goes into no code, whichever way
// it is written; .env is where it is kept, and git leaves that out.
func TestAKeyGoesNowhereButTheEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands here are for sh")
	}
	p := gitProject(t, map[string]string{"app.js": "start()\n"})
	p.AskSecret = func(context.Context, string, string) (string, error) { return fakeKey, nil }
	use(t, p, "ask_secret", map[string]any{"name": "STRIPE_SECRET_KEY", "why": "payments"})

	if got := use(t, p, "write_file", map[string]any{"path": "config.js", "content": "key = '" + fakeKey + "'\n"}); !strings.Contains(got, "Not written") || strings.Contains(got, fakeKey) {
		t.Errorf("written into code: %q", got)
	}
	// Seen in what a command prints, then put back by its name.
	shown := use(t, p, "run_command", map[string]any{"command": "echo OTHER_API_KEY=abc123def456ghi789"})
	name := foundName.FindString(shown)
	if name == "" {
		t.Fatalf("no name in %q", shown)
	}
	if got := use(t, p, "write_file", map[string]any{"path": "config.js", "content": "key = '" + name + "'\n"}); !strings.Contains(got, "Not written") {
		t.Errorf("put back into code: %q", got)
	}
	if got := use(t, p, "run_command", map[string]any{"command": "mkdir -p dist && echo \"k='$STRIPE_SECRET_KEY'\" > dist/main.js"}); !strings.Contains(got, "dist/main.js: STRIPE_SECRET_KEY") {
		t.Errorf("a command left a key in a build and nothing was said: %q", got)
	}
	// Reading the file it went into does not make the key at home there.
	use(t, p, "read_file", map[string]any{"path": "dist/main.js"})
	if got := use(t, p, "write_file", map[string]any{"path": "a.js", "content": "k='" + "sk_live_" + "UnSeen0UnSeen1UnSeen2'\n"}); !strings.Contains(got, "Not written") {
		t.Errorf("a real looking key written: %q", got)
	}
	if got := p.StrayKeys(time.Time{}); len(got) != 1 {
		t.Errorf("stray keys: %q", got)
	}
	for _, commit := range []map[string]any{{"command": "git add -A && git commit -m x"}, {"command": "git add dist; git commit -qm x"}} {
		if got := use(t, p, "run_command", commit); !strings.Contains(got, "Not committed") {
			t.Errorf("committed: %q", got)
		}
	}
	if err := os.RemoveAll(filepath.Join(p.Root, "dist")); err != nil {
		t.Fatal(err)
	}

	if got := use(t, p, "save_key", map[string]any{"key": "STRIPE_SECRET_KEY", "name": "STRIPE_SECRET_KEY"}); !strings.Contains(got, "Saved") || strings.Contains(got, fakeKey) {
		t.Fatalf("save_key: %q", got)
	}
	if got := use(t, p, "save_key", map[string]any{"key": name, "name": "OTHER_API_KEY"}); !strings.Contains(got, "Saved") {
		t.Fatalf("save_key of a found key: %q", got)
	}
	env, _ := os.ReadFile(filepath.Join(p.Root, ".env"))
	if want := "STRIPE_SECRET_KEY=" + fakeKey + "\nOTHER_API_KEY=abc123def456ghi789\n"; string(env) != want {
		t.Errorf(".env is %q", env)
	}
	if info, err := os.Stat(filepath.Join(p.Root, ".env")); err != nil || info.Mode().Perm() != 0600 {
		t.Errorf(".env: %v %v", info, err)
	}
	if exec.Command("git", "-C", p.Root, "check-ignore", "-q", ".env").Run() != nil {
		t.Error("git does not leave .env out")
	}
	if got := use(t, p, "run_command", map[string]any{"command": "git add -A && git -c user.name=T -c user.email=t@t.test commit -qm 'work' && echo made"}); !strings.Contains(got, "made") {
		t.Errorf("an ordinary commit: %q", got)
	}

	// A commit made inside a script is not seen before it runs: it is told after.
	script := "echo \"k='sk_live_" + "Scr1ptKey0Scr1ptKey1'\" | sed s/x9x// > conf.txt\ngit add conf.txt\ngit -c user.name=T -c user.email=t@t.test commit -qm conf\n"
	if err := os.WriteFile(filepath.Join(p.Root, "save.sh"), []byte(strings.Replace(script, "sk_live_", "sk_x9xlive_", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if got := use(t, p, "run_command", map[string]any{"command": "sh save.sh"}); !strings.Contains(got, "conf.txt") || !strings.Contains(got, "the key can be in it") {
		t.Errorf("a script committed a key and nothing was said: %q", got)
	}

	// Another session knows .env's keys without being told: a name built
	// while the command runs prints only names.
	fresh, err := NewProject(p.Root, p.ApproveCommand)
	if err != nil {
		t.Fatal(err)
	}
	if got := use(t, fresh, "run_command", map[string]any{"command": "f=.en; cat ${f}v"}); strings.Contains(got, fakeKey) || strings.Contains(got, "abc123def456ghi789") {
		t.Errorf("a command showed .env: %q", got)
	}
}

func TestANewEnvironmentFileIsNotCommitted(t *testing.T) {
	p := gitProject(t, map[string]string{"a.txt": "a\n"})
	if err := os.WriteFile(filepath.Join(p.Root, ".env.local"), []byte("PORT=1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", p.Root, "add", ".env.local").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	if got := use(t, p, "git", map[string]any{"action": "commit", "args": []string{"-m", "x"}}); !strings.Contains(got, "Not committed") {
		t.Errorf("committed: %q", got)
	}
	// One that is not staged stops a commit that takes it in, and no other.
	if out, err := exec.Command("git", "-C", p.Root, "rm", "-q", "--cached", ".env.local").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	if err := os.WriteFile(filepath.Join(p.Root, "new.txt"), []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for command, refused := range map[string]bool{"git add new.txt; git commit -m x": false, "git add . && git commit -m x": true, "git add new.txt .env.local && git commit -m x": true} {
		if got := p.commitRefusal(command); (got != "") != refused {
			t.Errorf("%s: %q", command, got)
		}
	}
	// What .gitignore leaves out is taken in by force alone.
	if err := os.WriteFile(filepath.Join(p.Root, ".gitignore"), []byte(".env.local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for command, refused := range map[string]bool{"git add . && git commit -m x": false, "git add -f .env.local && git commit -m x": true, "git add -Af; git commit -m x": true, "git add --force new.txt && git commit -m x": false} {
		if got := p.commitRefusal(command); (got != "") != refused {
			t.Errorf("%s: %q", command, got)
		}
	}
}

// A key the project's code already holds can be moved about in it, and a
// setting meant for the page may be in the page.
func TestOrdinaryWorkWithKeysGoesOn(t *testing.T) {
	p := gitProject(t, map[string]string{"fixture.js": "k = '" + fakeKey + "'\n", ".env": "VITE_MAP_KEY=fakefake0fakefake1\n", "page.js": "k = 'fakefake0fakefake1'\n"})
	name := foundName.FindString(use(t, p, "read_file", map[string]any{"path": "fixture.js"}))
	if got := use(t, p, "write_file", map[string]any{"path": "fixture.js", "content": "key = '" + name + "'\n"}); strings.Contains(got, "Not written") {
		t.Errorf("refused: %q", got)
	}
	// A made-up password in a test is read, changed beside and committed.
	if got := use(t, p, "write_file", map[string]any{"path": "login_test.js", "content": "login({password: 'hunter2hunter'})\n"}); strings.Contains(got, "Not written") {
		t.Errorf("refused: %q", got)
	}
	use(t, p, "read_file", map[string]any{"path": "login_test.js"})
	if got := use(t, p, "run_command", map[string]any{"command": "git add -A && git -c user.name=T -c user.email=t@t.test commit -qm work && echo made"}); !strings.Contains(got, "made") {
		t.Errorf("an ordinary commit: %q", got)
	}
	if got := p.StrayKeys(time.Time{}); len(got) != 0 {
		t.Errorf("stray keys: %q", got)
	}
	// The owner's switch turns all of it off.
	defer func(on bool) { HideFoundKeys = on }(HideFoundKeys)
	p.secrets.set("OWN_KEY", "fakefake9fakefake8")
	if p.secrets.keyInText("x fakefake9fakefake8", "") == "" {
		t.Error("the guard did not see a typed key")
	}
	HideFoundKeys = false
	if got := p.secrets.keyInText("x fakefake9fakefake8", ""); got != "" {
		t.Errorf("the guard is off: %q", got)
	}
}

type recorder struct{ sent []provider.Request }

func (r *recorder) Stream(_ context.Context, request provider.Request) (provider.Stream, error) {
	r.sent = append(r.sent, request)
	return nil, nil
}

// Every model is reached through one gate, whatever brought a key in, and
// the conversation itself is not changed by it.
func TestNoModelIsSentAKey(t *testing.T) {
	p := gitProject(t, map[string]string{"a.txt": "a\n"})
	r := &recorder{}
	gate := p.HideFrom(r)
	messages := []provider.Message{{Role: "user", Content: "use " + fakeKey}, {Role: "assistant", Content: "yes"}, {Role: "tool", Content: "KEY " + fakeKey}}
	for range 2 {
		_, _ = gate.Stream(context.Background(), provider.Request{Messages: messages})
	}
	p.secrets.set("LATER", "yes-a-later-key")
	_, _ = gate.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: "user", Content: "yes-a-later-key"}}})
	for _, request := range r.sent {
		for _, m := range request.Messages {
			if strings.Contains(m.Content, fakeKey) || strings.Contains(m.Content, "yes-a-later-key") {
				t.Errorf("a model was sent %q", m.Content)
			}
		}
	}
	if messages[0].Content != "use "+fakeKey || r.sent[0].Messages[1].Content != "yes" {
		t.Error("the gate changed more than what is sent")
	}
	if who, room := gate.(interface {
		Room(string, int) (string, int)
	}).Room("m", 7); who != "m" || room != 7 {
		t.Error("the room of a provider without backups changed")
	}
}

// A password that is one plain word is hidden wherever it is printed; a word
// that is also a user's name, or a default everyone knows, is not.
func TestAOneWordPasswordIsHidden(t *testing.T) {
	h := &heldSecrets{settings: map[string]string{"DB_PASSWORD": "sunshine", "PG_PASSWORD": "postgres", "API_SECRET": "falcon", "APP_NAME": "falcon"}}
	if got := h.hideOutput("sunshine postgres falcon sunshines"); got != "[DB_PASSWORD] postgres falcon sunshines" {
		t.Fatal(got)
	}
}

// What a command may not read includes the connected servers, the phone link
// and the runs other projects scheduled.
func TestMrCodesOwnPlacesAreClosedToCommands(t *testing.T) {
	hidden, _ := otherProjects(t.TempDir())
	all := strings.Join(append(hidden, secretPlaces...), "\n") + "\n"
	for _, place := range []string{"schedules\n", "schedules.json\n", ".mrcode/mcp.json\n", ".agent-phone\n"} {
		if !strings.Contains(all, place) {
			t.Errorf("%q is open", place)
		}
	}
}

// A key left behind by a command that ended in the background is told too.
func TestAKeyLeftInTheBackgroundIsTold(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands here are for sh")
	}
	p := gitProject(t, map[string]string{"app.js": "start()\n"})
	p.StateDir = t.TempDir()
	p.AskSecret = func(context.Context, string, string) (string, error) { return fakeKey, nil }
	use(t, p, "ask_secret", map[string]any{"name": "STRIPE_SECRET_KEY", "why": "payments"})
	ended := make(chan ShellView, 1)
	p.OnShellEnd = func(v ShellView) { ended <- v }
	use(t, p, "run_command", map[string]any{"command": "sleep 1; mkdir -p dist; echo \"k='$STRIPE_SECRET_KEY'\" > dist/main.js", "background": true})
	select {
	case v := <-ended:
		if !strings.Contains(v.Output, "dist/main.js: STRIPE_SECRET_KEY") || strings.Contains(v.Output, fakeKey) {
			t.Fatalf("not told, or the key itself is shown: %q", v.Output)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("it never ended")
	}
}

// A commit is read for what it takes in: all that changed, or what it names.
func TestACommitTakesInWhatItNames(t *testing.T) {
	for command, want := range map[string]string{
		"git commit -qa -m x": "all", "git commit -am 'a b'": "all", "git commit --all": "all", "git commit -m 'add a'": "",
		"git commit -m x src/a.js 'b c.js'": "src/a.js,b c.js", "git add a; git commit -qm x && ls b": "", "git commit -maa": "",
	} {
		all, named := committedToo(command)
		if got := strings.Join(named, ","); all != (want == "all") || !all && got != want {
			t.Errorf("%s: all=%t named=%q", command, all, got)
		}
	}
	for command, want := range map[string]string{
		"git add new.txt; git commit -m one": "new.txt", "git -c a.b=c add -- 'b c.js' src && git commit -m x": "b c.js,src", "git add a && git add b": "a,b",
		"git add .": "all", "git add -A": "all", "git add ./": "all", "git add *.js": "all", "git add $f": "all", "cd app && git add a": "all", "git -C app add a": "all", "git add a; git add -u": "all",
	} {
		all, named := addedToo(command)
		if got := strings.Join(named, ","); all != (want == "all") || !all && got != want {
			t.Errorf("%s: all=%t named=%q", command, all, got)
		}
	}
	if gitAdds.MatchString(quotedWords.ReplaceAllString(`git commit -m "please git add it"`, "''")) {
		t.Error("words of a message counted as a git add")
	}
}

// Keys are found in every environment file of the project, however deep, and a
// changed one is hidden in what was read before.
func TestKeysOfDeepAndChangedFiles(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "apps", "web", "server", "api")
	for _, dir := range []string{deep, filepath.Join(root, "node_modules", "x")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SERVICE_TOKEN=q8w7e6r5t4y3u2i1\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := envFiles(root); len(got) != 1 || filepath.Dir(got[0]) != deep {
		t.Fatalf("environment files: %q", got)
	}
	h := &heldSecrets{values: map[string]string{"SERVICE_TOKEN": "q8w7e6r5t4y3u2i1"}}
	h.hideKept("p0o9i8u7y6t5r4e3")
	h.values["SERVICE_TOKEN"] = "p0o9i8u7y6t5r4e3"
	if got := h.hideKept("p0o9i8u7y6t5r4e3"); strings.Contains(got, "p0o9") {
		t.Errorf("the new key is shown: %q", got)
	}
}

// A key nobody has seen is known by its shape: a script that writes one
// silently has its file put back, and no commit takes one in, also when the
// file was written in the same step. A refused commit stops no other command.
func TestAnUnseenKeyIsNotCommitted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands here are for sh")
	}
	key := "AKIA" + "Q7ZP4M2N8VB3KD1X"
	p := gitProject(t, map[string]string{"gen.sh": "a=AKIAQ7ZP\nprintf 'aws = \"%s4M2N8VB3KD1X\"\\n' $a > cfg.py\n"})
	commit := "git add -A && git -c user.name=T -c user.email=t@t.test commit -qm x"
	clean := func(when, said string) {
		t.Helper()
		if log, _ := exec.Command("git", "-C", p.Root, "log", "-p").CombinedOutput(); strings.Contains(string(log), key) || strings.Contains(said, key) {
			t.Fatalf("%s: the key got through:\n%s", when, said)
		}
	}
	got := use(t, p, "run_command", map[string]any{"command": "sh gen.sh"})
	if data, _ := os.ReadFile(filepath.Join(p.Root, "cfg.py")); strings.Contains(string(data), key) && !strings.Contains(got, "cfg.py") {
		t.Fatalf("it stayed and nothing was said: %s", got)
	}
	clean("written by a script", got)
	got = use(t, p, "run_command", map[string]any{"commands": []string{"printf 'aws = \"" + key + "\"\\n' > cfg.py", commit, "echo later"}})
	if !strings.Contains(got, "later") || strings.Contains(got, "Not run after that") {
		t.Fatalf("the rest did not run: %s", got)
	}
	clean("in one step", got)
	if err := os.WriteFile(filepath.Join(p.Root, "cfg.py"), []byte("aws = '"+key+"'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fresh, err := NewProject(p.Root, p.ApproveCommand)
	if err != nil {
		t.Fatal(err)
	}
	got = use(t, fresh, "run_command", map[string]any{"commands": []string{commit, "echo later"}})
	if !strings.Contains(got, "Not committed: cfg.py") || !strings.Contains(got, "[2] $ echo later\n") || strings.Contains(got, "Not run after that") {
		t.Fatalf("already there: %s", got)
	}
	clean("already there", got)
}

// An organisation's ID is no key: a file a command writes it into stays.
func TestAnAccountsIDIsNoKey(t *testing.T) {
	if got := shapedKeys("org: org_2abcdefghijklmnopqrstuvwxyz"); len(got) != 0 {
		t.Fatal(got)
	}
}

// A file that holds a sample key is moved, copied and added to like any other,
// and a file with a key nobody has seen stays, with a word about it.
func TestACommandKeepsTheFilesItMoves(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands here are for sh")
	}
	sample := "AKIA" + "Q7ZP4M2N8VB3KD1X"
	p := gitProject(t, map[string]string{"a.test.js": "k = '" + sample + "'\n", "notes.txt": "one\n"})
	p.StateDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(p.Root, "loose.txt"), []byte(sample+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got := use(t, p, "run_command", map[string]any{"command": "mkdir tests && git mv a.test.js tests/a.test.js && mv loose.txt tests/loose.txt"})
	for _, name := range []string{"tests/a.test.js", "tests/loose.txt"} {
		if data, _ := os.ReadFile(filepath.Join(p.Root, name)); !strings.Contains(string(data), sample) {
			t.Fatalf("%s is gone: %s", name, got)
		}
	}
	if strings.Contains(got, "does not belong") {
		t.Fatalf("a moved file is no new key: %s", got)
	}
	unseen := "AKIA" + "Z9XW3C5T7RL2HN6B"
	got = use(t, p, "run_command", map[string]any{"command": "printf 'two\\n%s%s\\n' AKIAZ9XW 3C5T7RL2HN6B >> notes.txt"})
	if data, _ := os.ReadFile(filepath.Join(p.Root, "notes.txt")); !strings.Contains(string(data), "two") || !strings.Contains(string(data), unseen) || !strings.Contains(got, "notes.txt") {
		t.Fatalf("%q: %s", data, got)
	}
}
