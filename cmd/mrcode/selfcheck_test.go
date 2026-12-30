package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// TestSelfCheckRender covers the 2.6 check: the screen can decide its colour
// and draw a frame without a terminal.
func TestSelfCheckRender(t *testing.T) {
	if err := selfCheck("render"); err != nil {
		t.Fatal(err)
	}
}

// TestSelfCheckThemes covers 5.3's theme check: no two themes are the same.
func TestSelfCheckThemes(t *testing.T) {
	if err := selfCheck("themes"); err != nil {
		t.Fatal(err)
	}
}

// TestSelfCheckRefusesAWrongPlatform covers the rule that a claim about a
// platform is made only after it ran there.
func TestSelfCheckRefusesAWrongPlatform(t *testing.T) {
	other := "linux"
	if runtime.GOOS == "linux" {
		other = "windows"
	}
	if err := selfCheck("platform-" + other); err == nil {
		t.Fatalf("a claim about %s was accepted while running on %s", other, runtime.GOOS)
	}
	if err := selfCheck("platform-" + runtime.GOOS); err != nil {
		t.Fatalf("this platform was not accepted: %v", err)
	}
}

// TestSelfCheckUnknown is a guard: an unknown check must fail loudly rather than
// pass silently.
func TestSelfCheckUnknown(t *testing.T) {
	if err := selfCheck("nothing-of-the-sort"); err == nil {
		t.Fatal("an unknown self-check passed")
	}
}

// A check counts as passed only when what it names was seen here: one that
// cannot run is skipped, and Ollama is proven by an answer.
func TestSelfCheckEvidence(t *testing.T) {
	t.Run("a run with no failure is kept for this build", func(t *testing.T) {
		useHome(t.Setenv, t.TempDir())
		if verifyHint() == "" {
			t.Error("a build nobody checked says nothing")
		}
		out := captureOutput(t, func() {
			if err := report([]verifyResult{{Name: "starts", State: checkPassed}, {Name: "sandbox", State: checkSkipped, Detail: "skipped: not here"}}); err != nil {
				t.Errorf("a skipped check failed the run: %v", err)
			}
		})
		if !strings.Contains(out, "1 passed, 0 failed, 1 skipped") || strings.Contains(strings.ToLower(out), "all ") {
			t.Errorf("a skipped check was reported as:\n%s", out)
		}
		if hint := verifyHint(); hint != "" {
			t.Errorf("a checked build says %q", hint)
		}
		defer func(was string) { version = was }(version)
		version = "another"
		if verifyHint() == "" {
			t.Error("another build passes for the checked one")
		}
	})
	out := captureOutput(t, func() {
		if report([]verifyResult{{Name: "starts", State: checkPassed}, {Name: "builds", State: checkFailed}}) == nil {
			t.Error("a failed check passed the run")
		}
	})
	if !strings.Contains(out, "1 passed, 1 failed, 0 skipped") {
		t.Errorf("a failed check was reported as:\n%s", out)
	}

	if err := checkDaily(); err != nil {
		t.Error(err)
	}
	if held := tools.HeldHere(); held != tools.SandboxNone && held != tools.SandboxOpenNet {
		if r := checkSandboxOn(runtime.GOOS); r.State != checkPassed || !strings.Contains(r.Detail, "network closed") {
			t.Errorf("a working sandbox: %+v", r)
		}
		if r := checkRealBuild(t.TempDir()); r.State != checkPassed || !strings.HasPrefix(r.Detail, "compiled · ") || strings.Contains(r.Detail, "not sandboxed") {
			t.Errorf("a sandboxed build: %+v", r)
		}
		// The same system without its sandbox program fails, it is not skipped.
		curl, _ := exec.LookPath("curl")
		t.Run("missing", func(t *testing.T) {
			if runtime.GOOS == "windows" {
				t.Skip("the sandbox there is Windows itself")
			}
			bin := t.TempDir()
			if err := os.Symlink(curl, filepath.Join(bin, "curl")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			if r := checkSandboxOn(runtime.GOOS); r.State != checkFailed || !strings.Contains(r.Detail, "not sandboxed") {
				t.Errorf("a missing sandbox: %+v", r)
			}
		})
	}
	t.Run("off", func(t *testing.T) {
		t.Setenv("MRCODE_SANDBOX", "off")
		for _, system := range []string{runtime.GOOS, "windows"} {
			if r := checkSandboxOn(system); r.State != checkSkipped {
				t.Errorf("a sandbox turned off on %s: %+v", system, r)
			}
		}
		if r := checkRealBuild(t.TempDir()); r.State != checkPassed || !strings.Contains(r.Detail, "not sandboxed") {
			t.Errorf("a build without a sandbox: %+v", r)
		}
	})

	defer func(was time.Duration) { ollamaWait = was }(ollamaWait)
	ollamaWait = time.Second
	models := `{"data":[{"id":"small"}]}`
	answer := "data: {\"choices\":[{\"delta\":{\"content\":\"ready\"}}]}\n\n"
	done := "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	for name, c := range map[string]struct{ catalog, reply, want string }{
		"a valid reply":    {models, answer + done, ""},
		"no models":        {`{"data":[]}`, "", "no models"},
		"an empty reply":   {models, done, "empty"},
		"a cut reply":      {models, answer + "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n", "did not finish"},
		"a silent service": {models, "wait", "no answer within"},
	} {
		var asked []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/models") {
				fmt.Fprint(w, c.catalog)
				return
			}
			body, _ := io.ReadAll(r.Body)
			asked = append(asked, string(body))
			if c.reply == "wait" {
				<-r.Context().Done()
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, c.reply)
		}))
		t.Setenv("OLLAMA_BASE_URL", server.URL+"/v1")
		var err error
		out := captureOutput(t, func() { err = selfCheck("provider-ollama") })
		server.Close()
		if c.want == "" && (err != nil || !strings.Contains(out, "small answered")) || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, said %q", name, err, out)
		}
		if len(asked) > 1 || len(asked) == 1 && (!strings.Contains(asked[0], `"model":"small"`) || strings.Contains(asked[0], `"tools"`)) {
			t.Errorf("%s: it asked %q", name, asked)
		}
	}
	t.Setenv("OLLAMA_BASE_URL", "http://127.0.0.1:1/v1")
	if err := selfCheck("provider-ollama"); err == nil || !strings.Contains(err.Error(), "could not reach") {
		t.Errorf("a service that is not there: %v", err)
	}
}

func captureOutput(t *testing.T, run func()) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	before := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = before }()
	run()
	data, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
