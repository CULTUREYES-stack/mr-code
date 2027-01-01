package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// packs puts a file and everything it imports into dist/app.js, as a bundler
// does. GUARD refuses a private one.
const packs = `package main

import (
	"os"
	"path"
	"regexp"
	"strings"
)

var from = regexp.MustCompile("from \"([^\"]*)\"")

func add(file string) string {
	data, err := os.ReadFile(file)
	if err != nil {
		os.Exit(1)
	}
	out := string(data)
	for _, m := range from.FindAllStringSubmatch(out, -1) {
		if GUARD && strings.Contains(m[1], "secret") {
			println("private:", m[1])
			os.Exit(1)
		}
		out += add(path.Join(path.Dir(file), m[1]) + ".ts")
	}
	return out
}

func main() {
	out := add("src/entry.ts")
	os.MkdirAll("dist", 0o755)
	os.WriteFile("dist/app.js", []byte(out), 0o644)
}
`

func shippingPlan(never string) string {
	return strings.Replace(fullPlan("- [ ] **1** Release\n  touches: release.go\n  scope: only public code ships\n  check: go run release.go\n"),
		"- Plain files, nothing else changes.", "- Plain files, nothing else changes.\n- **Ships:** `dist`, made by `go run release.go`, used by `git hash-object dist/app.js`\n- **Never ships:** "+never, 1)
}

// The mistake of the release that passed its own check: nothing leaked from
// the files it was written around, and a new one would have shipped. Mr. Code
// plants that one himself.
func TestTheFinalProofPlantsAPrivateFileInWhatShips(t *testing.T) {
	ownGoCache(t)
	entry, uses := "export const hi = \"hello\";\n", "import { key } from \"./secret\";\nexport const hi = key;\n"
	for name, c := range map[string]struct{ script, entry, want string }{
		"it only holds for today's files": {strings.Replace(packs, "GUARD", "false", 1), entry, "nothing stops src/secret.ts from shipping"},
		"it refuses a private file":       {strings.Replace(packs, "GUARD", "true", 1), entry, ""},
		"it ships one already":            {strings.Replace(packs, "GUARD", "false", 1), uses, "dist/app.js: the text of src/secret.ts"},
		"it cannot be built":              {"package main\n\nimport \"os\"\n\nfunc main() { os.Exit(3) }\n", entry, "could not be built"},
	} {
		t.Run(name, func(t *testing.T) {
			m, root := workerModel(t, "")
			m.sessionPath = filepath.Join(m.stateDir, "s.json")
			put := func(rel, text string) {
				full := filepath.Join(root, rel)
				if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			put(".gitignore", "dist/\n")
			put("src/secret.ts", "export const key = \"ledger-key-made-up-7f91\";\n")
			put("src/entry.ts", c.entry)
			put("release.go", c.script)
			if err := m.approveSpec([]byte(shippingPlan("src/secret.ts (the server's key)"))); err != nil {
				t.Fatal(err)
			}
			leaks, err := m.privateShipped(context.Background(), m.readSpec())
			got := strings.Join(leaks, "; ")
			if err != nil || c.want == "" && got != "" || !strings.Contains(got, c.want) {
				t.Fatalf("found %q %v, want %q", got, err, c.want)
			}
			if data, _ := os.ReadFile(filepath.Join(root, "src/entry.ts")); string(data) != c.entry {
				t.Errorf("the project's own file was changed: %s", data)
			}
			said := ""
			m.notify = func(text string) { said += text + "\n" }
			if _, err := m.finalProof(context.Background(), m.readSpec()); err != nil {
				t.Fatal(err)
			}
			board, err := m.evaluateSpec(context.Background(), m.readSpec())
			if proven := board.Proven == 1; err != nil || proven != (c.want == "") {
				t.Errorf("proven %t: %s %v", proven, board.Summary(), err)
			}
			// What the proof found is for a task to mend, and the owner reads it.
			byItself := strings.Contains(said, "Task 1's check did not pass")
			if c.want != "" && (board.NextID != "1" || board.FinalDue || !byItself && (!board.Reopened || !strings.Contains(said, strings.SplitN(strings.SplitN(leaks[0], "\n", 2)[0], ". ", 2)[0]))) {
				t.Errorf("nothing was opened to mend it: %+v, said %q", board, said)
			}
		})
	}
}

// A plan may name as private a file whose words it shows. The proof says so,
// and is satisfied by the line corrected, not by anything short of that.
func TestAPlanThatCallsPublicWordsPrivateIsCorrected(t *testing.T) {
	m, root := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "s.json")
	for rel, text := range map[string]string{
		".gitignore":    "dist/\n",
		"src/secret.ts": "export const key = \"ledger-key-made-up-7f91\";\n",
		"src/entry.ts":  "export const hi = \"welcome to the falcon show\";\n",
		"MRCODE.md":     "check: grep -q 'welcome to the falcon show' dist/app.js\n",
		"release.go":    strings.Replace(packs, "GUARD", "true", 1),
	} {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	prove := func(never string) string {
		if err := m.approveSpec([]byte(shippingPlan(never))); err != nil {
			t.Fatal(err)
		}
		report, err := m.finalProof(context.Background(), m.readSpec())
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	if report := prove("src/secret.ts, src/entry.ts"); !strings.Contains(report, "the text of src/entry.ts") || !strings.Contains(report, "off the 'Never ships' line") {
		t.Errorf("said %q", report)
	}
	if report := prove("src/secret.ts"); !strings.Contains(report, "Final proof passed") {
		t.Errorf("the corrected plan: %q", report)
	}
}

// A plan may write what ships with its full path. What is looked at is the
// copy, never the project itself, and the look is not skipped for it.
func TestAFullPathShipsLikeItsOwn(t *testing.T) {
	ownGoCache(t)
	m, root := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "s.json")
	for rel, text := range map[string]string{
		".gitignore":    "dist/\n",
		"src/secret.ts": "export const key = \"ledger-key-made-up-7f91\";\n",
		"src/entry.ts":  "export const hi = \"hello\";\n",
		"release.go":    strings.Replace(packs, "GUARD", "false", 1),
	} {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dist := filepath.ToSlash(filepath.Join(root, "dist"))
	plan := strings.NewReplacer("`dist`", "`"+dist+"`", "dist/app.js", dist+"/app.js").Replace(shippingPlan("src/secret.ts"))
	if err := m.approveSpec([]byte(plan)); err != nil {
		t.Fatal(err)
	}
	report, err := m.finalProof(context.Background(), m.readSpec())
	if err != nil || !strings.Contains(report, "nothing stops src/secret.ts from shipping") {
		t.Fatalf("the look was skipped: %q %v", report, err)
	}
	if !strings.Contains(report, "Only the owner takes one off") {
		t.Errorf("the list could be shortened instead: %q", report)
	}
	// What could not be told reaches Main at the end.
	m.shipsUnknown(m.readSpec().ID, "Not known here whether it could ship: a new private file.")
	if note := m.closing(context.Background(), m.readSpec()); !strings.Contains(note, "a new private file") {
		t.Errorf("Main is not told: %q", note)
	}
}

// A plan that hands something over says what never goes with it, in paths that
// are there, and names a command that only builds.
func TestAPlanSaysWhatNeverShips(t *testing.T) {
	m, root := workerModel(t, "")
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"scripts":{"release":"npm publish"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	silent := fullPlan("- [ ] **1** Site\n  touches: src/a.ts\n  scope: the site\n  check: npm run build && test -f dist/index.html\n")
	for want, plan := range map[string]string{
		"what never ships":       silent,
		"no file of the project": shippingPlan("src/none.ts"),
		"does more than build":   strings.Replace(shippingPlan("a.txt"), "go run release.go`", "npm run release`", 1),
	} {
		if _, _, err := m.proposedBlueprint(plan, true); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("PORT=80\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The ways plans write it: names with a dot in front, a folder the work
	// makes later, "built by".
	b := spec.ReadBlueprint("## Design\n- Ships: `dist/house.zip` (built by `python3 tools/make_zip.py`)\n- Never ships: `.env`, `.house/`, tools.\n")
	if b.ShipsBy != "python3 tools/make_zip.py" || !slices.Equal(b.Ships, []string{"dist/house.zip"}) || !slices.Equal(b.NeverShips, []string{".env", ".house/", "tools"}) {
		t.Errorf("read as: %q by %q, never %q", b.Ships, b.ShipsBy, b.NeverShips)
	}
	for line, by := range map[string]string{
		"`dist/a.zip` (built for release inspection by `python3 make.py --standin` — no key needed; the owner's real build is `python3 make.py`)": "python3 make.py --standin",
		"`dist`, made once a week with the script `npm run build`":                                                                                "npm run build",
		"`dist/`": "",
	} {
		if b := spec.ReadBlueprint("## Design\n- Ships: " + line + "\n"); b.ShipsBy != by || len(b.Ships) != 1 || b.ShipsUnread != "" {
			t.Errorf("%s\nread as: %q by %q, unread %q", line, b.Ships, b.ShipsBy, b.ShipsUnread)
		}
	}
	b = spec.ReadBlueprint("## Design\n- **Ships:** `dist/tours.js` — the single file, the one the owner puts on the website — made by `node build.ts`, which needs no key\n- **Never ships:** `src/partners/**` — what partners are paid, `.env`, notes\n")
	if b.ShipsBy != "node build.ts" || !slices.Equal(b.Ships, []string{"dist/tours.js"}) || !slices.Equal(b.NeverShips, []string{"src/partners/**", ".env", "notes"}) {
		t.Errorf("with words around the paths, read as: %q by %q, never %q", b.Ships, b.ShipsBy, b.NeverShips)
	}
	if _, _, err := m.proposedBlueprint(shippingPlan("`a.txt`, what partners are paid"), true); err == nil || !strings.Contains(err.Error(), "what partners are paid") {
		t.Errorf("something private was dropped in silence: %v", err)
	}
	if _, _, err := m.proposedBlueprint(strings.Replace(shippingPlan("a.txt"), "made by `go run", "see `go run", 1), true); err == nil || !strings.Contains(err.Error(), "without saying it makes") {
		t.Errorf("a command nobody reads was let through: %v", err)
	}
	later := strings.Replace(shippingPlan("a.txt, .env, .house/"), "- Plain files,", "- What was built is remembered in `.house/links.json`.\n- Plain files,", 1)
	if _, _, err := m.proposedBlueprint(later, true); err != nil {
		t.Errorf("a folder the plan makes later was refused: %v", err)
	}
	for _, never := range []string{"a.txt", "—"} {
		if _, _, err := m.proposedBlueprint(shippingPlan(never), true); err != nil {
			t.Errorf("Never ships: %s was refused: %v", never, err)
		}
	}
	if err := spec.Complete(fullPlan("- [ ] **1** Docs\n  touches: README.md\n  scope: words\n  check: grep -q x README.md\n")); err != nil {
		t.Errorf("a plan that ships nothing was asked about it: %v", err)
	}
}

// Names with no file behind them stop nothing, and the owner hears that
// nothing was looked for.
func TestNothingPrivateToLookForIsSaid(t *testing.T) {
	m, _ := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "s.json")
	ownGoCache(t)
	if err := os.WriteFile(filepath.Join(m.root, "release.go"), []byte("package main\n\nimport \"os\"\n\nfunc main() {\n\tos.MkdirAll(\"dist\", 0o755)\n\tos.WriteFile(\"dist/app.js\", []byte(\"hi\"), 0o644)\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.approveSpec([]byte(shippingPlan(".env"))); err != nil {
		t.Fatal(err)
	}
	said := ""
	m.notify = func(text string) { said += text }
	leaks, err := m.privateShipped(context.Background(), m.readSpec())
	if err != nil || len(leaks) > 0 || !strings.Contains(said, "nothing to look for") {
		t.Errorf("found %q %v, said %q", leaks, err, said)
	}
}

// A release that calls a live service is built with stand-ins for the owner's
// keys: the real one is used only with their yes, at every level.
func TestAReleaseIsNeverBuiltWithTheRealKey(t *testing.T) {
	ownGoCache(t)
	key := "sk_live_" + "FaKe0FaKe1FaKe2FaKe3"
	const calls = `package main

import (
	"os"
	"strings"
)

func main() {
	notes, _ := os.ReadFile("notes.txt")
	env, _ := os.ReadFile(".env")
	os.MkdirAll("dist", 0o755)
	seen, _ := os.OpenFile(os.Getenv("SEEN"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	seen.WriteString(string(notes) + string(env))
	if LIVE && !strings.Contains(string(notes), "FaKe0FaKe1") {
		println("401 from the service")
		os.Exit(1)
	}
	os.WriteFile("dist/page.html", []byte("hello LEAK"), 0o644)
}
`
	for name, c := range map[string]struct {
		live, leak string
		yes        bool
		want       string
	}{
		"it builds without the key": {"false", "", false, ""},
		"it ships the key":          {"false", "\" + string(notes) + \"", false, "dist/page.html: the key in notes.txt"},
		"it makes something else":   {"false", "", false, "made no such file"},
		"it needs the real key":     {"true", "", false, "and they said no"},
		"the owner lets it":         {"true", "", true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			m, root := workerModel(t, "")
			m.sessionPath, m.permissionMode = filepath.Join(m.stateDir, "s.json"), "trusted"
			// The build cache is written from inside every system's sandbox; /tmp
			// is a private one on Linux.
			seen := filepath.Join(os.Getenv("GOCACHE"), "seen-"+strings.ReplaceAll(name, " ", "-"))
			if err := os.MkdirAll(filepath.Dir(seen), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SEEN", seen)
			for rel, text := range map[string]string{"notes.txt": key + "\n", ".env": "SERVICE_TOKEN=" + "Zx81Zx82Zx83Zx84\n", ".gitignore": "dist/\n.env\n",
				"release.go": strings.NewReplacer("LIVE", c.live, "LEAK", c.leak).Replace(calls)} {
				if err := os.WriteFile(filepath.Join(root, rel), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			plan := strings.Replace(shippingPlan("notes.txt"), "dist/app.js", "dist/page.html", 1)
			if name == "it makes something else" {
				plan = strings.Replace(plan, "`dist`", "`out/site.zip`", 1)
			}
			if err := m.approveSpec([]byte(plan)); err != nil {
				t.Fatal(err)
			}
			asked := 0
			m.project.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
				if action == buildKeysAction {
					if asked++; m.decide(action, detail) != "ask" {
						t.Error("trusted answered for the owner")
					}
					return c.yes, nil
				}
				return true, nil
			}
			var leaks []string
			for range 3 {
				var err error
				if leaks, err = m.privateShipped(context.Background(), m.readSpec()); err != nil {
					t.Fatal(err)
				}
			}
			if got := strings.Join(leaks, "; "); c.want == "" && got != "" || !strings.Contains(got, c.want) {
				t.Errorf("found %q, want %q", got, c.want)
			}
			if want := map[string]int{"true": 1}[c.live]; asked != want {
				t.Errorf("asked %d times, want %d", asked, want)
			}
			held, err := os.ReadFile(seen)
			if err != nil || len(held) == 0 {
				t.Fatal("the release did not run")
			}
			if used := strings.Contains(string(held), key) || strings.Contains(string(held), "Zx81Zx82Zx83Zx84"); used != c.yes {
				t.Errorf("a real key was used: %t, the owner said yes: %t", used, c.yes)
			}
			if data, _ := os.ReadFile(filepath.Join(root, ".env")); !strings.Contains(string(data), "Zx81Zx82Zx83Zx84") {
				t.Error("the owner's own .env was changed")
			}
		})
	}
}

// The owner's card says when a new plan would let more ship.
func TestTheCardShowsWhenLessStaysPrivate(t *testing.T) {
	was, now := shippingPlan("a.txt, notes.txt"), shippingPlan("a.txt")
	if got := shipsChange(was, now); !strings.Contains(got, "What never ships was: a.txt, notes.txt\nand would be: a.txt") || strings.Contains(got, "command") {
		t.Errorf("said %q", got)
	}
	if got := shipsChange(was, was); got != "" {
		t.Errorf("no change, said %q", got)
	}
}

// What ships is built in a clean copy with nothing private in the project too:
// a release that works only on top of an earlier build is not delivered.
func TestWhatShipsIsBuiltTheWayItIsReceived(t *testing.T) {
	ownGoCache(t)
	m, root := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "s.json")
	for rel, text := range map[string]string{
		".gitignore":    "dist/\n",
		"dist/base.txt": "made here before\n",
		"release.go":    "package main\n\nimport \"os\"\n\nfunc main() {\n\tdata, err := os.ReadFile(\"dist/base.txt\")\n\tif err != nil {\n\t\tos.Exit(1)\n\t}\n\tos.MkdirAll(\"dist\", 0o755)\n\tos.WriteFile(\"dist/app.js\", data, 0o644)\n}\n",
	} {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.approveSpec([]byte(shippingPlan("nothing"))); err != nil {
		t.Fatal(err)
	}
	found, err := m.privateShipped(context.Background(), m.readSpec())
	if err != nil || len(found) != 1 || !strings.HasPrefix(found[0], notDelivered) {
		t.Fatalf("found %q %v", found, err)
	}
	report, err := m.finalProof(context.Background(), m.readSpec())
	if board, _ := m.evaluateSpec(context.Background(), m.readSpec()); err != nil || board.Built != 0 || !strings.Contains(report, notDelivered) || strings.Contains(report, "Never ships") {
		t.Fatalf("built %d, %v\n%s", board.Built, err, report)
	}
}

// What sends something out is known by what it does, not by a name it holds.
func TestWhatSendsSomethingOut(t *testing.T) {
	for command, want := range map[string]bool{
		"cargo build --features sync":     false,
		"cargo publish --features sync":   true,
		"npm run build:deploy":            false,
		"npm publish":                     true,
		"npm --silent publish":            true,
		"git push":                        true,
		"git -C ../site push origin main": true,
		"git stash push":                  false,
		"docker push me/app":              true,
	} {
		if got := sends(command); got != want {
			t.Errorf("%q: %t", command, got)
		}
	}
}

// A copy cannot write the project's installed packages: a release step such as
// npm ci leaves the project's node_modules exactly as it was.
func TestTheReleaseStepCannotWriteTheProjectsPackages(t *testing.T) {
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm is not installed")
	}
	ownGoCache(t)
	m, root := workerModel(t, "")
	for rel, text := range map[string]string{
		".gitignore":             "dist/\nnode_modules/\n",
		"package.json":           "{\"name\":\"app\",\"version\":\"1.0.0\",\"dependencies\":{}}\n",
		"package-lock.json":      "{\"name\":\"app\",\"version\":\"1.0.0\",\"lockfileVersion\":3,\"requires\":true,\"packages\":{\"\":{\"name\":\"app\",\"version\":\"1.0.0\"}}}\n",
		"node_modules/pkg/a.txt": "keep\n",
		"release.go":             "package main\n\nimport \"os\"\n\nfunc main() {\n\tos.MkdirAll(\"dist\", 0o755)\n\tos.WriteFile(\"dist/app.js\", []byte(\"ok\"), 0o644)\n}\n",
	} {
		putFile(t, root, rel, text)
	}
	snapshot := func() string {
		var entries []string
		_ = filepath.WalkDir(filepath.Join(root, "node_modules"), func(full string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(root, full)
			data, _ := os.ReadFile(full)
			entries = append(entries, filepath.ToSlash(rel)+"="+string(data))
			return nil
		})
		slices.Sort(entries)
		return strings.Join(entries, "\n")
	}
	before := snapshot()
	if !strings.Contains(before, "node_modules/pkg/a.txt=keep") {
		t.Fatalf("the project's packages were not there before: %q", before)
	}
	plan := strings.Replace(shippingPlan("nothing"),
		"made by `go run release.go`", "made by `npm ci --offline --audit=false --fund=false && go run release.go`", 1)
	if err := m.approveSpec([]byte(plan)); err != nil {
		t.Fatal(err)
	}
	_, _ = m.privateShipped(context.Background(), m.readSpec())
	if after := snapshot(); after != before {
		t.Fatalf("the release step changed the project's packages:\nwas: %q\nnow: %q", before, after)
	}
}

// A product is used in the same copy it was built in, with the packages the
// build installed there: a product that needs them starts.
func TestAProductThatNeedsItsInstalledPackagesStarts(t *testing.T) {
	ownGoCache(t)
	m, root := workerModel(t, "")
	putFile(t, root, "install.sh", "mkdir -p node_modules/dep\nprintf 'dep' > node_modules/dep/index.js\n")
	putFile(t, root, "release.go", "package main\n\nimport \"os\"\n\nfunc main() {\n\tos.MkdirAll(\"dist\", 0o755)\n\tos.WriteFile(\"dist/app.js\", []byte(\"ok\"), 0o644)\n}\n")
	plan := strings.Replace(shippingPlan("nothing"),
		"made by `go run release.go`", "made by `sh install.sh && go run release.go`", 1)
	plan = strings.Replace(plan,
		"used by `git hash-object dist/app.js`", "used by `git hash-object dist/app.js node_modules/dep/index.js`", 1)
	if err := m.approveSpec([]byte(plan)); err != nil {
		t.Fatal(err)
	}
	found, err := m.privateShipped(context.Background(), m.readSpec())
	if err != nil || len(found) != 0 {
		t.Fatalf("the product did not start where it was built: found %q %v", found, err)
	}
}
