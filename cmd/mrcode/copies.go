package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

// A separate copy is a git worktree of the project, kept beside the
// project's box (never inside it, so its folder holds no settings): another window works there without touching the same files. It has
// its own chats, plan and undo, and the project's own settings (permission,
// trust, rules, team, servers). /worktree back brings its changes in.

// gitVerb is a git call's subcommand, after any -c settings.
func gitVerb(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "-c" {
			i++
			continue
		}
		return args[i]
	}
	return ""
}

// gitIn runs git in dir, apart from the terminal, for at most a minute.
func gitIn(ctx context.Context, dir string, stdin []byte, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = tools.CommandEnv(os.Environ())
	// Reading a diff runs the folder's filters: in the sandbox, like Mr.
	// Code's other git reads. Making the copy writes outside the project.
	if gitVerb(args) == "diff" {
		tools.ProtectGit(ctx, nil, dir, cmd)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	tools.Detach(cmd)
	if err := cmd.Run(); err != nil {
		return out.String(), errors.New(gitSaid(errOut.String() + "\n" + err.Error()))
	}
	return out.String(), nil
}

func samePath(a, b string) bool {
	if ia, err := os.Stat(a); err == nil {
		if ib, err := os.Stat(b); err == nil {
			return os.SameFile(ia, ib)
		}
	}
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// copyParent says whether root is a separate copy, and of which project:
// the project's box and folder.
func copyParent(root string) (box, parent string, ok bool) {
	config, err := os.UserConfigDir()
	if err != nil {
		return "", "", false
	}
	copies := filepath.Join(config, "mrcode", "copies")
	if real, err := filepath.EvalSymlinks(copies); err == nil {
		copies = real
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	rel, err := filepath.Rel(copies, root)
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if err != nil || len(parts) != 2 || parts[0] == ".." {
		return "", "", false
	}
	box = filepath.Join(config, "mrcode", "projects", parts[0])
	data, err := os.ReadFile(filepath.Join(box, "folder"))
	parent = strings.TrimSpace(string(data))
	return box, parent, err == nil && parent != ""
}

// settingsDir is where the project's settings are kept: a copy uses its
// project's, so a choice made in one holds in the other.
func (m *model) settingsDir() string {
	if m.copyBox != "" {
		return m.copyBox
	}
	return m.stateDir
}

// noHooks keeps the owner's git hooks out of what Mr. Code runs in git to
// make or read a copy.
func noHooks(box string) string { return "core.hooksPath=" + filepath.Join(box, "no-hooks") }

// makeCopy makes a separate copy of the project at root, with its changes
// not yet committed and its new files, and returns its folder.
func makeCopy(ctx context.Context, root, box string) (string, error) {
	top, err := gitIn(ctx, root, nil, "rev-parse", "--show-toplevel")
	if err != nil || !samePath(strings.TrimSpace(top), root) {
		return "", errors.New("a separate copy needs the project to be a git folder of its own (git init, and one commit)")
	}
	if _, err := gitIn(ctx, root, nil, "rev-parse", "--verify", "HEAD"); err != nil {
		return "", errors.New("a separate copy starts from a commit: the project has none yet")
	}
	id := make([]byte, 4)
	_, _ = rand.Read(id)
	dir := filepath.Join(copiesOf(box), hex.EncodeToString(id))
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return "", err
	}
	if _, err := gitIn(ctx, root, nil, "-c", noHooks(box), "worktree", "add", "--detach", dir, "HEAD"); err != nil {
		return "", err
	}
	undo := func(err error) (string, error) {
		_, _ = gitIn(ctx, root, nil, "worktree", "remove", "--force", dir)
		return "", err
	}
	if diff, err := gitIn(ctx, root, nil, "-c", "core.fsmonitor=false", "diff", "--no-ext-diff", "--no-textconv", "HEAD", "--binary"); err != nil {
		return undo(err)
	} else if diff != "" {
		if _, err := gitIn(ctx, dir, []byte(diff), "apply", "--binary", "--whitespace=nowarn"); err != nil {
			return undo(fmt.Errorf("the changes not yet committed did not carry over: %w", err))
		}
	}
	untracked, err := gitIn(ctx, root, nil, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return undo(err)
	}
	for _, rel := range strings.Split(untracked, "\x00") {
		if rel == "" {
			continue
		}
		from := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Lstat(from)
		link := err == nil && info.Mode()&os.ModeSymlink != 0
		if err != nil || !link && !info.Mode().IsRegular() {
			continue
		}
		data, err := fileOrLink(from)
		to := filepath.Join(dir, filepath.FromSlash(rel))
		if err == nil {
			err = os.MkdirAll(filepath.Dir(to), 0o755)
		}
		if err == nil && link {
			err = os.Symlink(string(data), to)
		} else if err == nil {
			err = os.WriteFile(to, data, info.Mode().Perm())
		}
		if err != nil {
			return undo(err)
		}
	}
	tree, err := copyTree(ctx, dir, box)
	if err == nil {
		err = writeState(dir+".start", []byte(tree), false)
	}
	if err != nil {
		return undo(err)
	}
	return dir, nil
}

// fileOrLink is what git keeps of a path: a file's contents, or where a link
// leads.
func fileOrLink(path string) ([]byte, error) {
	if to, err := os.Readlink(path); err == nil {
		return []byte(to), nil
	}
	return os.ReadFile(path)
}

// copiesOf is the folder that holds a project's copies.
func copiesOf(box string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(box)), "copies", filepath.Base(box))
}

// copyTree records the copy's files as they are now, in the copy's own
// index, and returns that tree.
func copyTree(ctx context.Context, dir, box string) (string, error) {
	if _, err := gitIn(ctx, dir, nil, "-c", noHooks(box), "add", "-A"); err != nil {
		return "", err
	}
	tree, err := gitIn(ctx, dir, nil, "write-tree")
	return strings.TrimSpace(tree), err
}

// copyChange is one file a copy changed since it started or was last
// brought back.
type copyChange struct {
	path     string
	file     tools.CopiedFile
	conflict bool // the project's own file changed meanwhile
}

// copyChanges lists what the copy changed and the tree it is now.
func (m *model) copyChanges(ctx context.Context) ([]copyChange, string, error) {
	start, err := os.ReadFile(m.root + ".start")
	if err != nil {
		return nil, "", errors.New("this copy has no record of how it started")
	}
	now, err := copyTree(ctx, m.root, m.copyBox)
	if err != nil {
		return nil, "", err
	}
	names, err := gitIn(ctx, m.root, nil, "diff-tree", "-r", "-z", "--no-renames", "--name-status", strings.TrimSpace(string(start)), now)
	if err != nil {
		return nil, "", err
	}
	var changes []copyChange
	fields := strings.Split(names, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		status, rel := fields[i], fields[i+1]
		change := copyChange{path: rel}
		if status == "D" {
			change.file.Gone = true
		} else {
			path := filepath.Join(m.root, filepath.FromSlash(rel))
			info, err := os.Lstat(path)
			if err != nil {
				return nil, "", err
			}
			change.file.Link = info.Mode()&os.ModeSymlink != 0
			if change.file.Data, err = fileOrLink(path); err != nil {
				return nil, "", err
			}
			change.file.Mode = info.Mode()
		}
		var base []byte
		hadBase := status != "A"
		if hadBase {
			out, err := gitIn(ctx, m.root, nil, "cat-file", "blob", strings.TrimSpace(string(start))+":"+rel)
			if err != nil {
				return nil, "", err
			}
			base = []byte(out)
		}
		theirs, err := fileOrLink(filepath.Join(m.copyOf, filepath.FromSlash(rel)))
		has := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, "", err
		}
		if tools.IsRecordFile(rel) {
			// Only the rules come back: the project's record of its own plan
			// stays as it is there.
			mine, _ := tools.SplitRecord(string(change.file.Data))
			before, _ := tools.SplitRecord(string(base))
			now, record := tools.SplitRecord(string(theirs))
			if mine == before {
				continue
			}
			change.conflict = now != before
			contents := strings.TrimRight(mine, "\n")
			if record != "" {
				contents = strings.TrimLeft(contents+"\n\n"+record, "\n")
			}
			change.file = tools.CopiedFile{Data: []byte(contents + "\n"), Mode: change.file.Mode | 0o600}
			changes = append(changes, change)
			continue
		}
		change.conflict = has != hadBase || !bytes.Equal(theirs, base)
		changes = append(changes, change)
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].path < changes[j].path })
	return changes, now, nil
}

func (m *model) copyNotice(text string) { m.addBlock("notice", "Separate copy", text) }

// handleWorktree is /worktree: in a project, make or open a separate copy; in a
// copy, bring its changes back or drop it.
func (m *model) handleWorktree(text string) tea.Cmd {
	verb := strings.TrimSpace(strings.TrimPrefix(text, "/worktree"))
	ctx := context.Background()
	if m.copyBox == "" {
		if m.launch || m.stateDir == "" {
			m.copyNotice("Open a project first: a copy is of a project.")
			return nil
		}
		if verb == "new" {
			dir, err := makeCopy(ctx, m.root, m.stateDir)
			if err != nil {
				m.copyNotice("No copy made: " + err.Error())
				return nil
			}
			m.nextProject, m.openSession = dir, ""
			return tea.Quit
		}
		items := []menuItem{{label: "New copy", detail: "a separate folder of this project for this window; ignored files such as node_modules are not in it", pick: func(m *model) tea.Cmd { return m.handleWorktree("/worktree new") }}}
		copies, _ := filepath.Glob(filepath.Join(copiesOf(m.stateDir), "*"))
		for _, dir := range copies {
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				continue
			}
			items = append(items, menuItem{label: "Open copy " + filepath.Base(dir), detail: "go on working in it", pick: func(m *model) tea.Cmd {
				m.nextProject, m.openSession = dir, ""
				return tea.Quit
			}})
		}
		m.openMenu("Separate copies of "+filepath.Base(m.root), items)
		return nil
	}
	changes, now, err := m.copyChanges(ctx)
	if err != nil {
		m.copyNotice("Could not read the copy: " + err.Error())
		return nil
	}
	var names, conflicts []string
	for _, c := range changes {
		names = append(names, c.path)
		if c.conflict {
			conflicts = append(conflicts, c.path)
		}
	}
	switch verb {
	case "back":
		if len(changes) == 0 {
			m.copyNotice("Nothing changed in this copy since it started or was last brought back.")
			return nil
		}
		if len(conflicts) > 0 {
			m.copyNotice("Not brought back: these files changed in " + m.copyOf + " too, so one would undo the other:\n" + strings.Join(conflicts, "\n") + "\n\nAsk for them to be merged here: each file as it should be with both changes. Then put that same version in " + filepath.Base(m.copyOf) + " too, and /worktree back brings the rest.")
			return nil
		}
		m.openMenu("Bring back "+tasksWordAs(len(changes), "file")+" into "+filepath.Base(m.copyOf), []menuItem{
			{label: "Bring them back", detail: strings.Join(names, ", "), pick: func(m *model) tea.Cmd {
				// Either side may have changed while the list was open.
				changes, later, err := m.copyChanges(context.Background())
				if err == nil && (later != now || slices.ContainsFunc(changes, func(c copyChange) bool { return c.conflict })) {
					err = errors.New("files changed since this list opened. /worktree back shows them as they are now")
				}
				var parent *tools.Project
				if err == nil {
					parent, err = tools.NewProject(m.copyOf, nil)
				}
				if err == nil {
					parent.StateDir = m.copyBox
					files := map[string]tools.CopiedFile{}
					for _, c := range changes {
						files[c.path] = c.file
					}
					err = parent.BringIn(context.Background(), "copy "+filepath.Base(m.root)+": "+tasksWordAs(len(files), "file"), files)
				}
				if err == nil {
					err = writeState(m.root+".start", []byte(now), false)
				}
				if err != nil {
					m.copyNotice("Not brought back: " + err.Error())
					return nil
				}
				m.copyNotice(fmt.Sprintf("Brought back %s into %s. /undo there takes them back together. The copy stays; /worktree drop removes it.", tasksWordAs(len(changes), "file"), m.copyOf))
				return nil
			}},
			{label: "Not now", pick: func(*model) tea.Cmd { return nil }},
		})
	case "drop":
		detail := "nothing in it is left out"
		if len(changes) > 0 {
			detail = tasksWordAs(len(changes), "changed file") + " not brought back go with it"
		}
		if out, err := gitIn(ctx, m.root, nil, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z"); err != nil || strings.Trim(out, "\x00") != "" {
			ignored := strings.Split(strings.Trim(out, "\x00"), "\x00")
			more := ""
			if len(ignored) > 5 {
				more = fmt.Sprintf(" and %d more", len(ignored)-5)
			}
			if len(changes) == 0 {
				detail = "every change was brought back"
			}
			detail += "; what git ignores here goes too: " + strings.Join(ignored[:min(5, len(ignored))], ", ") + more
		}
		m.openMenu("Remove this copy and its chats", []menuItem{
			{label: "Remove it", detail: detail, pick: func(m *model) tea.Cmd {
				if _, err := gitIn(context.Background(), m.copyOf, nil, "worktree", "remove", "--force", m.root); err != nil {
					m.copyNotice("Not removed: " + err.Error())
					return nil
				}
				_ = os.Remove(m.root + ".start")
				if m.stateDir != "" && m.stateDir != m.copyBox {
					_ = os.RemoveAll(m.stateDir)
				}
				m.nextProject, m.openSession = m.copyOf, ""
				return tea.Quit
			}},
			{label: "Keep it", pick: func(*model) tea.Cmd { return nil }},
		})
	default:
		state := "nothing changed yet"
		if len(changes) > 0 {
			state = tasksWordAs(len(changes), "changed file") + ": " + strings.Join(names, ", ")
		}
		m.copyNotice("This window works in a separate copy of " + m.copyOf + " (" + state + ").\n/worktree back brings its changes in, as one step /undo takes back. /worktree drop removes it.")
	}
	return nil
}
