package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// joins puts every part into one file that ships. HOW says what it does with a
// private part, and MODE the rights of what it makes.
const joins = `package main

import (
	"os"
	"path/filepath"
	"strings"
)

func main() {
	out := ""
	files, _ := filepath.Glob("PARTS/*")
	kept, _ := filepath.Glob("kept/*")
	for _, f := range append(files, kept...) {
		f = filepath.ToSlash(f)
		private := strings.Contains(f, "client") || strings.HasPrefix(f, "kept/")
		if private && "HOW" == "leave" || strings.HasPrefix(f, "kept/") && "HOW" == "today" && strings.Contains(f, "one") {
			continue
		}
		if private && ("HOW" == "stop" || "HOW" == "today") {
			println("private: " + f)
			os.Exit(1)
		}
		data, _ := os.ReadFile(f)
		out += string(data)
	}
	if "HOW" == "needs" && !strings.Contains(out, "made-up-7f91") {
		println("no client to build from")
		os.Exit(1)
	}
	if "HOW" == "points" {
		out, _ = filepath.Abs("PARTS/open.EXT")
	}
	os.MkdirAll("dist", 0o755)
	os.WriteFile("dist/all.EXT", []byte(out), MODE)
	os.Chmod("dist/all.EXT", MODE)
}
`

// A private file is left out where what ships works without it, and stops the
// release only where it does not. The same for code and for data.
func TestAPrivateFileIsLeftOutWhereItCanBe(t *testing.T) {
	ownGoCache(t)
	for kind, p := range map[string]struct{ parts, ext, open, client string }{
		"app":  {"src", "js", "export const hello = \"hello to all of you\";\n", "export const token = \"sk_live_" + "FaKe0FaKe1FaKe2FaKe3\"; // made-up-7f91\n"},
		"data": {"rows", "csv", "city,visits in a year\nLiwa,120\n", "client name,owes the owner made-up-7f91\nsomeone,4000\n"},
	} {
		client := p.parts + "/client." + p.ext
		for name, c := range map[string]struct {
			how, mode, used, want, why, said string
		}{
			"it leaves it out":            {how: "leave", said: "Left out: " + client},
			"it ships it":                 {how: "ships", want: "dist/all." + p.ext + ": the text of " + client, why: "Without " + client + ", what ships still builds and"},
			"it cannot do without":        {how: "needs", want: "dist/all." + p.ext + ": the text of " + client, why: client + " cannot be left out"},
			"it stops for it":             {how: "stop", want: "stops because of " + client},
			"it stops for one of its own": {how: "today", want: "stops when there is a new private file, kept/"},
			"nobody else can read it":     {how: "leave", mode: "0o600", want: "only the account that builds it can read dist/all." + p.ext},
			"it points where it was made": {how: "points", used: "git hash-object \"$(cat dist/all." + p.ext + ")\"", want: "with only what ships there"},
			"it needs what stayed here":   {how: "leave", used: "git hash-object dist/all." + p.ext + " " + p.parts + "/open." + p.ext, want: "with only what ships there"},
		} {
			t.Run(kind+", "+name, func(t *testing.T) {
				if c.how == "points" && runtime.GOOS == "windows" {
					t.Skip("written for sh")
				}
				if c.mode != "" && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
					t.Skip("the rights of others cannot be tried here")
				}
				m, root := workerModel(t, "")
				m.sessionPath = filepath.Join(m.stateDir, "s.json")
				said := ""
				m.notify = func(text string) { said += text + "\n" }
				if c.mode == "" {
					c.mode = "0o644"
				}
				if c.used == "" {
					c.used = "git hash-object dist/all." + p.ext
				}
				files := map[string]string{".gitignore": "dist/\n", p.parts + "/open." + p.ext: p.open, client: p.client,
					"release.go": strings.NewReplacer("HOW", c.how, "PARTS", p.parts, "EXT", p.ext, "MODE", c.mode).Replace(joins)}
				never := client
				if c.how == "today" {
					delete(files, client)
					files["kept/one."+p.ext], never = p.client, "kept/"
				}
				for rel, text := range files {
					full := filepath.Join(root, filepath.FromSlash(rel))
					if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if err := m.approveSpec([]byte(strings.Replace(shippingPlan(never), "git hash-object dist/app.js", c.used, 1))); err != nil {
					t.Fatal(err)
				}
				found, err := m.privateShipped(context.Background(), m.readSpec())
				if got := strings.Join(found, "; "); err != nil || c.want == "" && got != "" || !strings.Contains(got, c.want) || !strings.Contains(m.leaksWhy, c.why) || !strings.Contains(said, c.said) || c.why == "" && m.leaksWhy != "" || c.said == "" && strings.Contains(said, client) {
					t.Fatalf("found %q %v\nwhy %q\nsaid %q", got, err, m.leaksWhy, said)
				}
				report, err := m.finalProof(context.Background(), m.readSpec())
				if err != nil || strings.Contains(report, "Final proof passed") != (c.want == "") || !strings.Contains(report, c.why) {
					t.Fatalf("%v\n%s", err, report)
				}
				if c.how == "needs" && !strings.Contains(report, "no client to build from") {
					t.Fatalf("the reason is missing: %s", report)
				}
			})
		}
	}
}

// A private file inside the folder that ships is found there.
func TestAPrivateFileInsideWhatShipsIsFound(t *testing.T) {
	m, root := workerModel(t, "")
	for rel, text := range map[string]string{"site/index.html": "hello to all of you", "site/notes.txt": "what the owner owes"} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	plan := strings.Replace(shippingPlan("site/notes.txt"), "`dist`, made by `go run release.go`, used by `git hash-object dist/app.js`", "`site`", 1)
	if err := m.approveSpec([]byte(plan)); err != nil {
		t.Fatal(err)
	}
	found, err := m.privateShipped(context.Background(), m.readSpec())
	if err != nil || len(found) != 1 || !strings.HasPrefix(found[0], "site/notes.txt: ") {
		t.Fatalf("found %q %v", found, err)
	}
}

// A plan says how who gets it uses it, and with a command that only does that.
func TestAPlanSaysHowWhatShipsIsUsed(t *testing.T) {
	m, _ := workerModel(t, "")
	used := ", used by `git hash-object dist/app.js`"
	for with, want := range map[string]string{
		"":                             "does not say how who gets it uses it",
		", used by `true`":             "does not say how who gets it uses it",
		", used by `npm publish dist`": "does more than use it",
		used:                           "",
	} {
		_, _, err := m.proposedBlueprint(strings.Replace(shippingPlan("a.txt"), used, with, 1), true)
		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", with, err)
		}
	}
	if got := shipsChange(shippingPlan("a.txt"), strings.Replace(shippingPlan("a.txt"), used, "", 1)); !strings.Contains(got, "What who gets it runs was: git hash-object dist/app.js") {
		t.Errorf("the card says %q", got)
	}
}

// What ships broke: the next final proof looks at that first, runs no other
// check while it is still broken, and every one of them once it holds.
func TestABrokenReleaseIsLookedAtAlone(t *testing.T) {
	m, root := workerModel(t, "")
	m.headless = true // nobody to say the file may stay
	putFile(t, root, "site/index.html", "hello to all of you")
	putFile(t, root, "site/notes.txt", "what the owner owes")
	plan := strings.Replace(shippingPlan("site/notes.txt"), "`dist`, made by `go run release.go`, used by `git hash-object dist/app.js`", "`site`", 1)
	plan = strings.Replace(plan, "check: go run release.go", "check: git hash-object site/index.html", 1)
	if err := m.approveSpec([]byte(plan)); err != nil {
		t.Fatal(err)
	}
	open := m.readSpec()
	ran := func() (n int) {
		runs, err := m.taskReceipts(open.ID, open.Tasks[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range runs {
			if run.Status != reopenedStatus {
				n++
			}
		}
		return n
	}
	proof := func(want string) {
		t.Helper()
		if said, err := m.finalProof(t.Context(), open); err != nil || !strings.Contains(said, want) {
			t.Fatalf("%v\n%s", err, said)
		}
	}
	proof("holds what never ships")
	first := ran()
	putFile(t, root, "other.txt", "a try that does not mend it")
	proof("holds what never ships")
	if first == 0 || ran() != first {
		t.Fatalf("%d checks, then %d", first, ran())
	}
	if err := os.Remove(filepath.Join(root, "site", "notes.txt")); err != nil {
		t.Fatal(err)
	}
	proof("Final proof passed")
	if ran() != first+1 {
		t.Fatalf("the last proof ran %d checks", ran()-first)
	}
}
