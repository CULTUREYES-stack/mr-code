package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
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
	Proven    int
	Tasks     int
	Next      string
}

// readState asks git and the disk what is true now. It never guesses: a value it
// could not read is left empty and shown as unknown.
func (m *model) readState() stateOf {
	s := stateOf{Folder: m.root}
	if dir, err := sessionDir(m.root); err == nil {
		m.stateDir = dir
	}
	s.Branch = m.git("rev-parse", "--abbrev-ref", "HEAD")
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
	if s.Upstream != "" {
		if counts := m.git("rev-list", "--left-right", "--count", "HEAD...@{u}"); counts != "" {
			fields := strings.Fields(counts)
			if len(fields) == 2 {
				fmt.Sscanf(fields[0], "%d", &s.Ahead)
				fmt.Sscanf(fields[1], "%d", &s.Behind)
			}
		}
		switch {
		case s.Upstream == "":
			s.Pushed = "unknown: no upstream"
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
			s.Proven = board.Proven
			s.Tasks = board.Total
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
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// stateReport puts the state on screen, in words, in one place. It is the answer
// to "where does this project actually stand", and it is never assembled from
// what an earlier report claimed.
func (m *model) stateReport() string {
	s := m.readState()
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", accentBold.Render("Where this project stands"))
	fmt.Fprintf(&b, "  folder     %s\n", s.Folder)
	if s.Branch == "" {
		b.WriteString("  git        not a git repository\n")
	} else {
		fmt.Fprintf(&b, "  branch     %s\n", s.Branch)
		fmt.Fprintf(&b, "  commit     %s  %s\n", s.Commit, s.Subject)
		if !s.When.IsZero() {
			fmt.Fprintf(&b, "  when       %s\n", s.When.Local().Format("2 January 2006, 15:04"))
		}
		fmt.Fprintf(&b, "  pushed     %s\n", s.Pushed)
		switch {
		case s.Dirty == 0 && s.Untracked == 0:
			b.WriteString("  changes    none\n")
		default:
			fmt.Fprintf(&b, "  changes    %d modified, %d untracked\n", s.Dirty, s.Untracked)
		}
	}
	if s.Blueprint == "" {
		b.WriteString("  blueprint  not locked\n")
	} else {
		fmt.Fprintf(&b, "  blueprint  %s\n", s.Blueprint[:12])
		fmt.Fprintf(&b, "  proven     %d of %d\n", s.Proven, s.Tasks)
		if s.Next != "" {
			fmt.Fprintf(&b, "  next       %s\n", s.Next)
		}
	}
	return b.String()
}
