package main

import (
	"cmp"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// stateOf is the honest record of where the project stands right now. Every line
// comes from asking git or reading a file — never from memory, never from a
// note written earlier that may since have gone stale.
type stateOf struct {
	Folder    string
	Branch    string
	Commit    string
	Subject   string
	When      time.Time
	Dirty     int
	Untracked int
	Upstream  string
	Ahead     int
	Behind    int
	Pushed    string // "pushed", "not pushed", or "unknown"
	Blueprint string // the locked spec id, or "" when nothing is locked
	Proven    string
	Next      string
}

// readState asks git and the disk what is true now. It never guesses: a value it
// could not read is left empty and shown as unknown.
func (m *model) readState() stateOf {
	// It only reads: the side chat reads the model's folders at the same time.
	s := stateOf{Folder: m.root}
	s.Branch = m.branch()
	s.Commit = m.git("rev-parse", "--short", "HEAD")
	s.Subject = m.git("log", "-1", "--pretty=%s")
	if at := m.git("log", "-1", "--pretty=%cI"); at != "" {
		if parsed, err := time.Parse(time.RFC3339, at); err == nil {
			s.When = parsed
		}
	}
	for _, line := range strings.Split(m.git("status", "--porcelain"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "??") {
			s.Untracked++
		} else {
			s.Dirty++
		}
	}
	s.Upstream = m.git("rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}")
	if s.Pushed = "unknown: no upstream"; s.Upstream != "" {
		read := false
		if counts := m.git("rev-list", "--left-right", "--count", "HEAD...@{u}"); counts != "" {
			fields := strings.Fields(counts)
			if len(fields) == 2 {
				fmt.Sscanf(fields[0], "%d", &s.Ahead)
				fmt.Sscanf(fields[1], "%d", &s.Behind)
				read = true
			}
		}
		switch {
		case !read:
			s.Pushed = "unknown: git could not compare it with " + s.Upstream
		case s.Ahead == 0 && s.Behind == 0:
			s.Pushed = "pushed"
		case s.Ahead > 0 && s.Behind == 0:
			s.Pushed = fmt.Sprintf("not pushed · %d commit(s) ahead", s.Ahead)
		case s.Ahead == 0 && s.Behind > 0:
			s.Pushed = fmt.Sprintf("behind by %d commit(s)", s.Behind)
		default:
			s.Pushed = fmt.Sprintf("diverged · %d ahead, %d behind", s.Ahead, s.Behind)
		}
	}

	// The spec, read from disk, through the one evaluator.
	if m.project != nil {
		if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err == nil && board.Total > 0 {
			s.Blueprint = board.SpecID
			s.Proven = board.Count()
			s.Next = board.Next
		}
	}
	return s
}

// git runs one read-only git command and returns its trimmed output, or "" when
// it fails. Read-only on purpose: asking where things stand must never change
// anything.
func (m *model) git(args ...string) string {
	cmd := exec.Command("git", append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false"}, args...)...)
	cmd.Dir = m.root
	tools.ProtectGit(context.Background(), m.project, m.root, cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// branch is the branch the project is on, also before its first commit.
func (m *model) branch() string {
	return cmp.Or(m.git("rev-parse", "--abbrev-ref", "HEAD"), m.git("symbolic-ref", "--short", "HEAD"))
}
