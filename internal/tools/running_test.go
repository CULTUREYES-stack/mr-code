package tools

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func freePort(t *testing.T) string {
	t.Helper()
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	_, port, _ := net.SplitHostPort(held.Addr().String())
	return port
}

// Stopping the work stops the check that runs, and what it started.
func TestAStoppedCheckEnds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	p, err := NewProject(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, stop)
	began := time.Now()
	result, err := p.RunCommand(PlanCheck(ProofCommand(ctx)), "sleep 20", 0)
	if took := time.Since(began); took > 10*time.Second || err == nil || result.Execution == nil || result.Execution.Status != "interrupted" {
		t.Fatalf("after %s: %+v %v", took, result.Execution, err)
	}
}

func TestAServiceIsSeenRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("written for sh")
	}
	needsPython(t)
	defer func(wait time.Duration) { answerWait = wait }(answerWait)
	answerWait = time.Second
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "health"), []byte("all   is\nwell"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Nobody is asked: the owner approved the command with the plan.
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	at, serve := "http://127.0.0.1:"+port, "echo ready to serve; python3 -m http.server --bind 127.0.0.1 "+port
	for name, c := range map[string]struct {
		command string
		asks    []Ask
		why     string
		facts   int
		unseen  bool
	}{
		"answers":     {serve, []Ask{{at + "/health", "is well"}, {at + "/", "health"}}, "", 2, false},
		"other words": {serve, []Ask{{at + "/health", "is broken"}}, `did not answer with "is broken".`, 1, false},
		"no page":     {serve, []Ask{{at + "/none", "Error"}}, `did not answer with "Error"`, 1, false},
		"stops":       {"echo no port given; exit 3", []Ask{{at + "/", "x"}}, "no port given", 0, false},
		"elsewhere":   {serve, []Ask{{"http://example.com/", "x"}}, "not on this computer", 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			seen, err := p.SeeRunning(context.Background(), c.command, c.asks)
			if err != nil || c.why == "" && seen.Why != "" || !strings.Contains(seen.Why, c.why) || len(seen.Facts) != c.facts || seen.Unseen != c.unseen {
				t.Fatalf("%+v %v", seen, err)
			}
			if answers(context.Background(), at) {
				t.Fatal("it is still running")
			}
		})
	}
	// What someone else already runs there is never taken for the work.
	held, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("is well")) })}
	go func() { _ = server.Serve(held) }()
	defer server.Close()
	if seen, err := p.SeeRunning(context.Background(), serve, []Ask{{at + "/health", "is well"}}); err != nil || !seen.Unseen || !strings.Contains(seen.Why, "already answers") {
		t.Fatalf("%+v %v", seen, err)
	}
}

func TestACheckIsWatched(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	p, err := NewProject(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	for use, want := range map[string]Watch{"87 40": {CardSeen: true, CardWorked: true}, "0 0": {CardSeen: true}, "none": {}} {
		bin := t.TempDir()
		if use != "none" {
			script := "#!/bin/sh\necho '# gpu pid type sm mem command'\nfor p in $(pgrep -f 'sleep 1\\.317$'); do echo \"0 $p C " + use + " python\"; done\n"
			if err := os.WriteFile(filepath.Join(bin, "nvidia-smi"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
		seen := &Watch{Card: true}
		if _, err := p.RunCommand(Watching(PlanCheck(context.Background()), seen), "echo 42; sleep 1.317", 0); err != nil {
			t.Fatal(err)
		}
		if seen.Output != "42\n" || seen.Took < 1300*time.Millisecond || seen.Took > time.Minute || seen.CardSeen != want.CardSeen || seen.CardWorked != want.CardWorked {
			t.Errorf("%s: %+v", use, seen)
		}
	}
}

// needsPython lets a computer without python3 pass the test over; the build
// servers have it, so there it is a failure.
func needsPython(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		if os.Getenv("CI") != "" && runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		t.Skip("uses python3")
	}
}
